package pluginloader

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest/config"
	"github.com/nicolasbonnici/gorest/database"
	"github.com/nicolasbonnici/gorest/plugin"
)

type PluginFactory func() plugin.Plugin

var (
	pluginFactories = make(map[string]PluginFactory)
	pluginMutex     sync.RWMutex
)

func RegisterPluginFactory(name string, factory PluginFactory) {
	pluginMutex.Lock()
	defer pluginMutex.Unlock()
	pluginFactories[name] = factory
}

func LoadPlugins(configs []config.PluginConfig, version string) (*plugin.PluginRegistry, error) {
	registry := plugin.NewPluginRegistry()

	pluginInfos, err := collectPluginDependencies(configs)
	if err != nil {
		return nil, err
	}

	if err := validateDependencies(pluginInfos, configs); err != nil {
		return nil, err
	}

	sortedPlugins, err := resolveInitializationOrder(pluginInfos)
	if err != nil {
		return nil, err
	}

	core := CoreVersion()
	for _, pInfo := range sortedPlugins {
		p := pInfo.factory()

		if mp, ok := p.(plugin.ManifestProvider); ok {
			if err := mp.Manifest().CheckCompatibility(core); err != nil {
				return nil, fmt.Errorf("plugin '%s' is incompatible: %w", pInfo.name, err)
			}
		}

		enrichedConfig := make(map[string]interface{})
		for k, v := range pInfo.config.Config {
			enrichedConfig[k] = v
		}
		enrichedConfig[plugin.ConfigKeyVersion] = version

		if len(pInfo.dependencies) > 0 {
			deps := make(map[string]plugin.Plugin)
			for _, depName := range pInfo.dependencies {
				if depPlugin, ok := registry.Get(depName); ok {
					deps[depName] = depPlugin
				}
			}
			enrichedConfig[plugin.ConfigKeyDependencies] = deps
		}

		if err := p.Initialize(enrichedConfig); err != nil {
			return nil, fmt.Errorf("failed to initialize plugin '%s' (depends on: %v): %w",
				pInfo.name, pInfo.dependencies, err)
		}

		registry.Register(p)
	}

	return registry, nil
}

func ApplyGlobalMiddleware(registry *plugin.PluginRegistry, app *fiber.App) {
	middlewareOrder := []string{"requestid", "logger", "ratelimit", "cors", "contenttype"}
	for _, pluginName := range middlewareOrder {
		if p, ok := registry.Get(pluginName); ok {
			if mw, ok := p.(plugin.Middleware); ok {
				app.Use(mw.Handler())
			}
		}
	}
}

// SetupPluginEndpoints mounts every plugin's routes on router, in
// initialization order, then checks the write routes each plugin added: one
// with no RBAC guard in its chain is reported, unless the plugin's manifest
// declares it public. app is the application router belongs to; the check
// needs it to see middleware mounted on parent groups.
func SetupPluginEndpoints(registry *plugin.PluginRegistry, app *fiber.App, router fiber.Router) error {
	if router == nil {
		router = app
	}
	for _, p := range registry.Ordered() {
		setupPlugin, ok := p.(plugin.EndpointSetup)
		if !ok {
			continue
		}
		before := routeKeys(app)
		if err := setupPlugin.SetupEndpoints(router); err != nil {
			return fmt.Errorf("failed to setup endpoints for plugin '%s': %w", p.Name(), err)
		}
		if err := checkWriteGuards(p, app, router, before); err != nil {
			return err
		}
	}
	return nil
}

func InjectSharedConfig(configs []config.PluginConfig, db database.Database, appConfig *config.Config, registry *plugin.PluginRegistry) []config.PluginConfig {
	enriched := make([]config.PluginConfig, len(configs))
	for i, cfg := range configs {
		enrichedCfg := make(map[string]interface{})
		for k, v := range cfg.Config {
			enrichedCfg[k] = v
		}

		// The host owns the database and app config; a plugin cannot override
		// them. Everything else is a default the plugin's own block may
		// already set, and that value wins.
		enrichedCfg[plugin.ConfigKeyDatabase] = db
		enrichedCfg[plugin.ConfigKeyAppConfig] = appConfig
		setDefault(enrichedCfg, plugin.ConfigKeyPaginationLimit, appConfig.Pagination.DefaultLimit)
		setDefault(enrichedCfg, plugin.ConfigKeyMaxPaginationLimit, appConfig.Pagination.MaxLimit)
		setDefault(enrichedCfg, legacyKeyPaginationMaxLimit, appConfig.Pagination.MaxLimit)
		setDefault(enrichedCfg, plugin.ConfigKeyPaginationCount, appConfig.Pagination.Count)
		setDefault(enrichedCfg, plugin.ConfigKeyServerScheme, appConfig.Server.Scheme)
		setDefault(enrichedCfg, plugin.ConfigKeyServerHost, appConfig.Server.Host)
		setDefault(enrichedCfg, plugin.ConfigKeyServerPort, appConfig.Server.Port)

		if cfg.Name == "openapi" {
			if registry != nil {
				enrichedCfg["plugin_registry"] = registry
			}
			projectRoot, err := findProjectRoot()
			if err == nil {
				dtosDir := filepath.Join(projectRoot, appConfig.Codegen.Output.DTOs)
				enrichedCfg["dtos_directory"] = dtosDir
			}
		}

		enriched[i] = config.PluginConfig{
			Name:    cfg.Name,
			Enabled: cfg.Enabled,
			Config:  enrichedCfg,
		}
	}
	return enriched
}

// legacyKeyPaginationMaxLimit is the name core injected before v0.8. It is
// still filled so plugins outside this repository keep their limit for one
// release; read plugin.ConfigKeyMaxPaginationLimit instead.
const legacyKeyPaginationMaxLimit = "pagination_max_limit"

func setDefault(cfg map[string]any, key string, value any) {
	if _, ok := cfg[key]; !ok {
		cfg[key] = value
	}
}

func LoadAllCommandPlugins(db database.Database, cfg *config.Config) ([]plugin.Plugin, error) {
	var commandPlugins []plugin.Plugin

	pluginConfig := map[string]interface{}{
		"database": db,
		"config":   cfg,
	}

	pluginMutex.RLock()
	defer pluginMutex.RUnlock()

	for name, factory := range pluginFactories {
		p := factory()
		if err := p.Initialize(pluginConfig); err != nil {
			return nil, fmt.Errorf("failed to initialize plugin '%s': %w", name, err)
		}

		if _, ok := p.(plugin.CommandProvider); ok {
			commandPlugins = append(commandPlugins, p)
		}
	}

	return commandPlugins, nil
}

func findProjectRoot() (string, error) {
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
