package gorest

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	recovermw "github.com/gofiber/fiber/v3/middleware/recover"

	"github.com/nicolasbonnici/gorest/auth"
	"github.com/nicolasbonnici/gorest/config"
	"github.com/nicolasbonnici/gorest/crud"
	"github.com/nicolasbonnici/gorest/database"
	_ "github.com/nicolasbonnici/gorest/database/mysql"
	_ "github.com/nicolasbonnici/gorest/database/postgres"
	_ "github.com/nicolasbonnici/gorest/database/sqlite"
	"github.com/nicolasbonnici/gorest/logger"
	"github.com/nicolasbonnici/gorest/middleware"
	"github.com/nicolasbonnici/gorest/migrations"
	coremigrations "github.com/nicolasbonnici/gorest/migrations/core"
	"github.com/nicolasbonnici/gorest/plugin"
	"github.com/nicolasbonnici/gorest/pluginloader"
	"github.com/nicolasbonnici/gorest/processor"
	"github.com/nicolasbonnici/gorest/response"
)

var Version = "dev"

type Config struct {
	ConfigPath     string
	RegisterRoutes func(router fiber.Router, db database.Database, paginationLimit, paginationMaxLimit int, pluginRegistry *plugin.PluginRegistry)
}

func Start(cfg Config) {
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = "."
	}

	appConfig, err := config.Load(cfg.ConfigPath)
	if err != nil {
		logger.Log.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}

	if err := appConfig.Validate(); err != nil {
		logger.Log.Error("Invalid configuration", "error", err)
		os.Exit(1)
	}

	// Initialize response package with version
	response.Initialize(Version)
	// Outside development the version header only helps someone match the
	// deployment against a CVE list.
	if !strings.EqualFold(appConfig.Server.Environment, "development") {
		response.DisablePoweredBy()
	}

	// Applied before any processor is built so generated resources and plugins
	// alike inherit the configured strategy.
	processor.SetDefaultCountMode(crud.CountMode(appConfig.Pagination.Count))

	// API handlers are I/O-bound (they wait on the database), so the pool
	// should allow well above GOMAXPROCS concurrent connections. pgx's default
	// (max(4, NumCPU)) throttles throughput under load; default to 25 and let
	// operators tune it via database.pool in the config.
	poolCfg := database.PoolConfig{
		MaxOpen: appConfig.Database.Pool.MaxOpen,
		MaxIdle: appConfig.Database.Pool.MaxIdle,
	}
	if poolCfg.MaxOpen <= 0 {
		poolCfg.MaxOpen = 25
	}
	// database/sql keeps only 2 idle connections, so without this MySQL and
	// SQLite open and immediately discard one per concurrent request. pgx has
	// no idle ceiling and ignores it.
	if poolCfg.MaxIdle <= 0 {
		poolCfg.MaxIdle = poolCfg.MaxOpen
	}
	db, err := database.OpenWithPool("", appConfig.Database.URL, poolCfg)
	if err != nil {
		logger.Log.Error("DB connection failed", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	// Initialize auth service if enabled
	authService, err := auth.NewService(appConfig.Auth, db)
	if err != nil {
		logger.Log.Error("Failed to initialize auth service", "error", err)
		os.Exit(1)
	}
	if authService != nil {
		logger.Log.Info("Authentication service enabled")
	}

	// Fiber reads a non-positive BodyLimit as "unlimited", so a config built
	// without SetDefaults must not silently uncap the server.
	bodyLimit := appConfig.Server.BodyLimit
	if bodyLimit <= 0 {
		bodyLimit = config.DefaultBodyLimit
	}

	app := fiber.New(fiber.Config{
		BodyLimit:    bodyLimit,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  120 * time.Second,
		ErrorHandler: func(c fiber.Ctx, err error) error {
			code := fiber.StatusInternalServerError
			if e, ok := err.(*fiber.Error); ok {
				code = e.Code
			}
			return c.Status(code).JSON(fiber.Map{
				"error": err.Error(),
			})
		},
	})

	// First in the chain so it covers every later middleware and handler. A
	// panic in a request used to take the whole process down with it: one
	// malformed query parameter was enough to stop serving everyone.
	app.Use(recovermw.New(recovermw.Config{
		EnableStackTrace: !strings.EqualFold(appConfig.Server.Environment, "production"),
		StackTraceHandler: func(c fiber.Ctx, e any) {
			logger.Log.Error("Recovered from panic in request handler",
				"panic", e,
				"method", c.Method(),
				"path", c.Path(),
			)
		},
	}))

	app.Use(middleware.Security())
	app.Use(middleware.CORS(appConfig.Server.CORSOrigins))
	app.Use(middleware.RequestID())
	app.Use(middleware.Logger(appConfig.Server.Environment))
	app.Use(middleware.ContentNegotiation())

	if appConfig.Server.CompressionEnabled {
		app.Use(middleware.Compress(appConfig.Server.CompressionLevel))
	}

	if appConfig.Server.RateLimitEnabled {
		app.Use(middleware.RateLimit(appConfig.Server.RateLimitRPS, appConfig.Server.RateLimitBurst))
	}

	if authService != nil {
		app.Use(authService.OptionalMiddleware())
		logger.Log.Info("Auth optional middleware registered")
	}

	enrichedConfigs := pluginloader.InjectSharedConfig(appConfig.Plugins, db, appConfig, nil)

	pluginRegistry, err := pluginloader.LoadPlugins(enrichedConfigs, Version)
	if err != nil {
		logger.Log.Error("Failed to load plugins", "error", err)
		os.Exit(1)
	}

	if err := runMigrations(context.Background(), db, authService, appConfig.RBAC.Enabled, pluginRegistry, appConfig.Plugins); err != nil {
		if err != migrations.ErrNoPendingMigrations {
			logger.Log.Error("Failed to run migrations", "error", err)
			os.Exit(1)
		}
	}

	if openAPIPlugin, ok := pluginRegistry.Get("openapi"); ok {
		enrichedConfigs = pluginloader.InjectSharedConfig(appConfig.Plugins, db, appConfig, pluginRegistry)
		for _, cfg := range enrichedConfigs {
			if cfg.Name == "openapi" {
				if err := openAPIPlugin.Initialize(cfg.Config); err != nil {
					logger.Log.Error("Failed to reinitialize openapi plugin", "error", err)
					os.Exit(1)
				}
				break
			}
		}
	}

	pluginloader.ApplyGlobalMiddleware(pluginRegistry, app)

	// Determine the router to use for plugin endpoints
	var router fiber.Router
	if appConfig.API.Versioning.Enabled {
		apiVersion := appConfig.API.Versioning.Version
		if apiVersion == "" {
			apiVersion = Version
			if apiVersion == "" || apiVersion == "dev" {
				apiVersion = "v1"
			}
		}
		router = app.Group("/" + apiVersion)
		logger.Log.Info("API versioning enabled", "version", apiVersion, "prefix", "/"+apiVersion)
	} else {
		router = app
		logger.Log.Info("API versioning disabled", "routes_at_root", true)
	}

	if err := pluginloader.SetupPluginEndpoints(pluginRegistry, app, router); err != nil {
		logger.Log.Error("Failed to setup plugin endpoints", "error", err)
		os.Exit(1)
	}

	// Register auth routes if auth is enabled
	if authService != nil {
		authService.RegisterRoutes(router)
		logger.Log.Info("Auth endpoints registered", "prefix", "/auth")

		cleanupCtx, stopCleanup := context.WithCancel(context.Background())
		defer stopCleanup()
		authService.StartRefreshTokenCleanup(cleanupCtx)
	}

	if cfg.RegisterRoutes != nil {
		cfg.RegisterRoutes(router, db, appConfig.Pagination.DefaultLimit, appConfig.Pagination.MaxLimit, pluginRegistry)
	} else {
		logger.Log.Warn("No routes registered. Set Config.RegisterRoutes to register your API endpoints.")
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	go func() {
		port := fmt.Sprintf("%d", appConfig.Server.Port)

		url := appConfig.Server.Scheme + "://" + appConfig.Server.Host
		if (appConfig.Server.Scheme == "http" && appConfig.Server.Port != 80) ||
			(appConfig.Server.Scheme == "https" && appConfig.Server.Port != 443) {
			url += ":" + port
		}

		logger.Log.Info("REST API running", "port", port, "url", url, "version", Version)
		logger.Log.Info("Environment", "env", appConfig.Server.Environment)
		if err := app.Listen(":" + port); err != nil {
			logger.Log.Error("Server failed", "error", err)
			os.Exit(1)
		}
	}()

	<-quit
	logger.Log.Info("Shutting down server gracefully")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := app.ShutdownWithContext(ctx); err != nil {
		logger.Log.Warn("Server forced to shutdown", "error", err)
	}

	// After the server stops accepting requests and before the database
	// closes, so a plugin can still flush buffered writes.
	if err := pluginRegistry.Close(ctx); err != nil {
		logger.Log.Warn("Plugin shutdown failed", "error", err)
	}

	db.Close()
	logger.Log.Info("Server shutdown complete")
}

func runMigrations(ctx context.Context, db database.Database, authService *auth.Service, rbacEnabled bool, pluginRegistry *plugin.PluginRegistry, pluginConfigs []config.PluginConfig) error {
	configMap := make(map[string]config.PluginConfig)
	for _, cfg := range pluginConfigs {
		configMap[cfg.Name] = cfg
	}

	var sources []migrations.MigrationSource
	pluginToSourceName := make(map[string]string)

	// Add core auth migrations if auth is enabled
	if authService != nil {
		authMigrations := coremigrations.GetAuthMigrations()
		sources = append(sources, authMigrations)
		logger.Log.Info("Registered core auth migrations", "source", authMigrations.Name())
	}

	if rbacEnabled {
		rbacMigrations := coremigrations.GetRBACMigrations()
		sources = append(sources, rbacMigrations)
		logger.Log.Info("Registered core rbac migrations", "source", rbacMigrations.Name())
	}

	for _, p := range pluginRegistry.GetAll() {
		migProvider, hasMigrations := p.(plugin.MigrationProvider)
		if !hasMigrations {
			continue
		}

		pluginCfg, exists := configMap[p.Name()]
		if !exists {
			continue
		}

		migrationsConfig, hasMigConfig := pluginCfg.Config["migrations"].(map[string]interface{})
		if !hasMigConfig {
			continue
		}

		enabled, ok := migrationsConfig["enabled"].(bool)
		if !ok || !enabled {
			continue
		}

		source := migProvider.MigrationSource()
		if migSource, ok := source.(migrations.MigrationSource); ok {
			sources = append(sources, migSource)
			sourceName := migSource.Name()
			pluginToSourceName[p.Name()] = sourceName

			logger.Log.Info("Registered migrations", "plugin", p.Name(), "source", sourceName, "dependencies", migProvider.MigrationDependencies())
		}
	}

	if len(sources) == 0 {
		logger.Log.Info("No plugin migrations to run")
		return nil
	}

	migrator := migrations.NewMigrator(db, sources...)

	for _, p := range pluginRegistry.GetAll() {
		migProvider, ok := p.(plugin.MigrationProvider)
		if !ok {
			continue
		}

		sourceName, exists := pluginToSourceName[p.Name()]
		if !exists {
			continue
		}

		deps := migProvider.MigrationDependencies()
		if len(deps) == 0 {
			continue
		}

		mappedDeps := make([]string, 0, len(deps))
		for _, depPluginName := range deps {
			if depSourceName, ok := pluginToSourceName[depPluginName]; ok {
				mappedDeps = append(mappedDeps, depSourceName)
			}
		}

		if len(mappedDeps) > 0 {
			migrator.SetSourceDependencies(sourceName, mappedDeps)
		}
	}

	logger.Log.Info("Running migrations", "sources", len(sources))

	if err := migrator.Up(ctx); err != nil {
		return err
	}

	logger.Log.Info("Migrations completed successfully")
	return nil
}

func FindProjectRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = parent
	}
}
