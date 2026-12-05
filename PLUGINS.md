# GoREST Plugin System

A comprehensive plugin architecture for extending your REST API with modular, reusable components.

## Overview

The plugin system provides **3 distinct plugin types** for customization:

1. **Middleware Plugins** - HTTP middleware that runs on every or specific requests 
2. **Endpoint Plugins** - Create custom HTTP endpoints
3. **Command Plugins** - Add CLI commands to the code generator

## Architecture

All plugins are located in `/plugins/` and are organized by functionality:
- Each plugin has its own directory
- Plugins register themselves using `init()` functions
- Configuration is managed through `gorest.yaml`
- Plugins can access shared resources (database, config, etc.)

Soon there will be a repository avaailable

## Built-in Plugins

### Middleware Plugins

| Plugin | Description | Configuration |
|--------|-------------|---------------|
| `ratelimit` | Rate limiting with configurable limits | `requests_per_second`, `burst` |
| `contenttype` | Content-Type validation and negotiation | None |
| `auth` | JWT authentication middleware | `jwt_secret`, `jwt_ttl` |

**Core Middleware (always enabled, no plugin needed):**
- **Security Headers** - X-Frame-Options, X-Content-Type-Options, CSP, HSTS, etc.
- **CORS** - Cross-Origin Resource Sharing (configure via `server.cors_origins` in YAML)
- **RequestID** - Unique request ID generation and tracking with UUID v4
- **Logger** - Structured request/response logging with JSON output

### Endpoint Plugins

| Plugin | Description | Endpoints Created | Repository |
|--------|-------------|-------------------|------------|
| `auth` | User authentication with JWT | `POST /login` | Built-in |
| `status` | Status check with database ping | `GET /status` | [gorest-status](https://github.com/nicolasbonnici/gorest-status) |
| `openapi` | OpenAPI documentation UI | `GET /openapi`, `GET /openapi.json` | [gorest-openapi](https://github.com/nicolasbonnici/gorest-openapi) |

### Command Plugins

| Plugin | Description | Command | Repository |
|--------|-------------|---------|------------|
| `benchmark` | API performance benchmarking | `go run cmd/main.go` | [gorest-benchmark](https://github.com/nicolasbonnici/gorest-benchmark) |

## Plugin Interfaces

### 1. Plugin (required)

The required contract is two methods. Everything else is an optional interface
the loader discovers with a type assertion.

```go
type Plugin interface {
    Name() string
    Initialize(config map[string]any) error
}
```

Assert every interface a plugin means to implement, so a signature drift fails
the build instead of silently dropping the plugin's routes:

```go
var (
    _ plugin.Plugin           = (*MyPlugin)(nil)
    _ plugin.EndpointSetup    = (*MyPlugin)(nil)
    _ plugin.ManifestProvider = (*MyPlugin)(nil)
)
```

### 2. Typed configuration

`plugin.DecodeConfig[T]` turns the config map into a typed, validated struct
plus the host environment. `T` must implement `Validate() error`; it may
implement `SetDefaults()`, which runs before decoding so keys the host leaves
out keep their default. A value of the wrong type is an error naming the key.

```go
type Config struct {
    MaxDepth           int `json:"max_depth"`
    PaginationLimit    int `json:"pagination_limit"`
    MaxPaginationLimit int `json:"max_pagination_limit"`
}

func (c *Config) SetDefaults()    { c.MaxDepth = 5 }
func (c *Config) Validate() error { /* ... */ return nil }

func (p *MyPlugin) Initialize(raw map[string]any) error {
    cfg, env, err := plugin.DecodeConfig[Config](raw)
    if err != nil {
        return err
    }
    p.config, p.db = cfg, env.DB // env also carries AppConfig, Deps, Version
    return nil
}
```

### 3. Manifest (optional, required once the registry ships)

```go
func (p *MyPlugin) Manifest() plugin.Manifest {
    return plugin.Manifest{
        Version:      "0.8.0",
        GoREST:       ">=0.8.0 <0.9.0",
        Dependencies: []string{"translatable"},
        WriteRoutes: []plugin.Route{
            {Method: "POST", Path: "/things"},
            {Method: "POST", Path: "/hooks/stripe", Public: true},
        },
    }
}
```

The loader refuses a plugin whose `GoREST` range excludes the running core
(development builds are always accepted) or whose dependencies are not
enabled. Manifest dependencies are merged with `PluginDependencies`.

### 4. Endpoints and the write-route check

```go
type EndpointSetup interface {
    SetupEndpoints(router fiber.Router) error
}
```

Mount mutating routes behind the core chains:

```go
func (p *MyPlugin) SetupEndpoints(r fiber.Router) error {
    chains := rbac.ChainConfig{
        AuthMiddleware: p.config.AuthMiddleware,
        RoleHierarchy:  p.config.RoleHierarchy,
        SuperuserRole:  p.config.SuperuserRole,
        WriteRoles:     p.config.WriteRoles,
    }
    router.Mount(r.Get, "/things", rbac.ReadChain(chains), p.list)
    router.Mount(r.Post, "/things", rbac.WriteChain(p.db, chains), p.create)
    return nil
}
```

After each plugin's `SetupEndpoints`, the loader walks the routes it added. A
POST, PUT, PATCH or DELETE route is accepted when its chain, or a `Use`
middleware on one of its parent paths, contains `rbac.RequireAuthenticated`,
`rbac.RequireRole`, `rbac.RequireAnyRole` or a handler wrapped in
`rbac.Guard`, or when the manifest declares it `Public`. Any other write route
fails the boot. A host that must still run a non-compliant plugin can set
`pluginloader.StrictWriteGuards = false` before `gorest.Start`, which turns the
failure back into a warning.

### 5. Middleware (optional)

```go
type Middleware interface {
    Handler() fiber.Handler
}
```

Only plugins with a real global handler implement it.

### 6. Shutdown (optional)

```go
type Closer interface {
    Close(ctx context.Context) error
}
```

`gorest.Start` calls `Close` after the server stops accepting requests and
before the database closes, in reverse initialization order, so a plugin can
flush buffers through its dependencies.
### 7. Command Provider Plugin (Optional)

Implement this interface to add CLI commands:

```go
type CommandProvider interface {
    Commands() []Command
}

type Command interface {
    Name() string
    Description() string
    Run(ctx *CommandContext) *CommandResult
}
```

**Example:**

```go
func (p *MyPlugin) Commands() []plugin.Command {
    return []plugin.Command{
        &MyCommand{plugin: p},
    }
}

type MyCommand struct {
    plugin *MyPlugin
}

func (c *MyCommand) Name() string {
    return "mycommand"
}

func (c *MyCommand) Description() string {
    return "Runs my custom command"
}

func (c *MyCommand) Run(ctx *plugin.CommandContext) *plugin.CommandResult {
    // Access database
    db := c.plugin.db

    // Report progress
    if ctx.ProgressCallback != nil {
        ctx.ProgressCallback("Processing...")
    }

    // Return result
    return &plugin.CommandResult{
        Success: true,
        Message: "Command completed successfully",
        FilesCreated: []string{"output.txt"},
    }
}
```

## Configuration

### Basic Configuration (gorest.yaml)

```yaml
plugins:
  - name: ratelimit
    enabled: true
    config:
      requests_per_second: 100
      burst: 200

  - name: auth
    enabled: true
    config:
      jwt_secret: "${JWT_SECRET}"
      jwt_ttl: 3600

server:
  cors_origins: "*"
```

### Environment Variables in Configuration

Use `${VAR_NAME}` syntax to reference environment variables:

```yaml
server:
  cors_origins: "${CORS_ORIGINS}"

plugins:
  - name: auth
    enabled: true
    config:
      jwt_secret: "${JWT_SECRET}"
      jwt_ttl: 900
```

**Example .env:**
```bash
JWT_SECRET=your-secret-key-at-least-32-chars
CORS_ORIGINS=http://localhost:3000,https://myapp.com
DATABASE_URL=postgres://user:pass@localhost:5432/db
```

### Shared Configuration

The loader fills these keys when the plugin's own config block does not set
them; a value the plugin sets wins. Read them through the `plugin.ConfigKey*`
constants, or let `DecodeConfig` map them onto `json` tags.

| Key | Constant | Source |
|-----|----------|--------|
| `database` | `ConfigKeyDatabase` | host database (always the host's) |
| `config` | `ConfigKeyAppConfig` | host `*config.Config` (always the host's) |
| `pagination_limit` | `ConfigKeyPaginationLimit` | `pagination.default_limit` |
| `max_pagination_limit` | `ConfigKeyMaxPaginationLimit` | `pagination.max_limit` |
| `pagination_count` | `ConfigKeyPaginationCount` | `pagination.count` |
| `server_scheme`, `server_host`, `server_port` | `ConfigKeyServer*` | `server.*` |

`pagination_max_limit` is still filled for one release for plugins outside
this repository; it is deprecated.

## Registration

### Method 1: Auto-Registration (Recommended)

Use `init()` function to register your plugin factory:

```go
package myplugin

import "github.com/nicolasbonnici/gorest/pluginloader"

func init() {
    pluginloader.RegisterPluginFactory("myplugin", NewPlugin)
}
```

### Method 2: Manual Registration

Register in your main application:

```go
import (
    "github.com/nicolasbonnici/gorest/pluginloader"
    customplugins "yourapp/plugins"
)

func init() {
    pluginloader.RegisterPluginFactory("myplugin", customplugins.NewPlugin)
}
```

## Complete Examples

### Example 1: Custom Header Plugin

**File:** `/plugins/customheader/customheader.go`

```go
package customheader

import (
    "github.com/gofiber/fiber/v2"
    "github.com/nicolasbonnici/gorest/plugin"
    "github.com/nicolasbonnici/gorest/pluginloader"
)

func init() {
    pluginloader.RegisterPluginFactory("customheader", NewPlugin)
}

type CustomHeaderPlugin struct {
    headerName  string
    headerValue string
}

func NewPlugin() plugin.Plugin {
    return &CustomHeaderPlugin{}
}

func (p *CustomHeaderPlugin) Name() string {
    return "customheader"
}

func (p *CustomHeaderPlugin) Initialize(cfg map[string]interface{}) error {
    if name, ok := cfg["header_name"].(string); ok {
        p.headerName = name
    } else {
        p.headerName = "X-Custom-Header"
    }

    if value, ok := cfg["header_value"].(string); ok {
        p.headerValue = value
    } else {
        p.headerValue = "GoREST"
    }

    return nil
}

func (p *CustomHeaderPlugin) Handler() fiber.Handler {
    return func(c *fiber.Ctx) error {
        c.Set(p.headerName, p.headerValue)
        return c.Next()
    }
}
```

**Configuration:**
```yaml
plugins:
  - name: customheader
    enabled: true
    config:
      header_name: "X-App-Name"
      header_value: "${APP_NAME}"
```

### Example 2: Audit Log Plugin

**File:** `/plugins/auditlog/auditlog.go`

```go
package auditlog

import (
    "context"
    "time"

    "github.com/gofiber/fiber/v2"
    "github.com/nicolasbonnici/gorest/database"
    "github.com/nicolasbonnici/gorest/plugin"
    "github.com/nicolasbonnici/gorest/pluginloader"
)

func init() {
    pluginloader.RegisterPluginFactory("auditlog", NewPlugin)
}

type AuditLogPlugin struct {
    db database.Database
}

func NewPlugin() plugin.Plugin {
    return &AuditLogPlugin{}
}

func (p *AuditLogPlugin) Name() string {
    return "auditlog"
}

func (p *AuditLogPlugin) Initialize(cfg map[string]interface{}) error {
    if db, ok := cfg["database"].(database.Database); ok {
        p.db = db
    }
    return nil
}

func (p *AuditLogPlugin) Handler() fiber.Handler {
    return func(c *fiber.Ctx) error {
        start := time.Now()

        // Call next handler
        err := c.Next()

        // Log after response
        duration := time.Since(start)

        // Extract user from auth plugin
        userID := ""
        if user := c.Locals("authenticated_user"); user != nil {
            // Type assertion based on your auth plugin
            userID = "user_id_from_context"
        }

        // Save to database
        if p.db != nil {
            query := `INSERT INTO audit_log (user_id, method, path, status, duration_ms, created_at)
                     VALUES ($1, $2, $3, $4, $5, $6)`
            p.db.Exec(context.Background(), query,
                userID,
                c.Method(),
                c.Path(),
                c.Response().StatusCode(),
                duration.Milliseconds(),
                time.Now(),
            )
        }

        return err
    }
}
```

### Example 3: Webhook Endpoint Plugin

**File:** `/plugins/webhook/webhook.go`

```go
package webhook

import (
    "github.com/gofiber/fiber/v2"
    "github.com/nicolasbonnici/gorest/plugin"
    "github.com/nicolasbonnici/gorest/pluginloader"
)

func init() {
    pluginloader.RegisterPluginFactory("webhook", NewPlugin)
}

type WebhookPlugin struct {
    secret string
}

func NewPlugin() plugin.Plugin {
    return &WebhookPlugin{}
}

func (p *WebhookPlugin) Name() string {
    return "webhook"
}

func (p *WebhookPlugin) Initialize(cfg map[string]interface{}) error {
    if secret, ok := cfg["webhook_secret"].(string); ok {
        p.secret = secret
    }
    return nil
}

func (p *WebhookPlugin) Handler() fiber.Handler {
    return func(c *fiber.Ctx) error {
        return c.Next()
    }
}

// SetupEndpoints creates the webhook endpoint
func (p *WebhookPlugin) SetupEndpoints(app *fiber.App) error {
    app.Post("/webhook", func(c *fiber.Ctx) error {
        // Verify signature
        signature := c.Get("X-Webhook-Signature")
        if signature != p.secret {
            return c.Status(401).JSON(fiber.Map{"error": "invalid signature"})
        }

        // Process webhook payload
        var payload map[string]interface{}
        if err := c.BodyParser(&payload); err != nil {
            return c.Status(400).JSON(fiber.Map{"error": "invalid payload"})
        }

        // Handle webhook (e.g., send to queue, process async)
        // ...

        return c.JSON(fiber.Map{"status": "received"})
    })

    return nil
}
```

**Configuration:**
```yaml
plugins:
  - name: webhook
    enabled: true
    config:
      webhook_secret: "${WEBHOOK_SECRET}"
```

## Middleware Execution Order

Security headers and plugins are applied in a specific order for optimal security and functionality:

```
1. security     - Add security headers (core middleware)
2. cors         - Handle CORS (core middleware)
3. requestid    - Generate unique request ID (core middleware)
4. logger       - Log incoming request (core middleware)
5. ratelimit    - Check rate limits
6. contenttype  - Validate Content-Type
7. auth         - JWT authentication (optional, route-specific)
```

**Note:** Security headers, CORS, RequestID, and Logger are applied first as core middleware before any plugins. This ensures all requests are protected, tracked, and logged regardless of plugin configuration.

**Custom Plugin Order:**

To customize the plugin order, modify `/pluginloader/loader.go`:

```go
func ApplyGlobalMiddleware(registry *plugin.PluginRegistry, app *fiber.App) {
    middlewareOrder := []string{
        "myplugin",      // Your custom plugin
        "ratelimit",
        "contenttype",
    }
    // ...
}
```

## Plugin Configuration Reference

### Auth Plugin

```yaml
plugins:
  - name: auth
    enabled: true
    config:
      jwt_secret: "${JWT_SECRET}"    # Required: Secret key for JWT signing (min 32 chars)
      jwt_ttl: 900                   # Token expiry in seconds (default: 900 = 15 min)
```

**Creates endpoints:**
- `POST /login` - Authenticate with email/password, returns JWT token

### Rate Limit Plugin

```yaml
plugins:
  - name: ratelimit
    enabled: true
    config:
      requests_per_second: 100       # Max requests per second per IP
      burst: 200                     # Max burst size
```

### OpenAPI Plugin

```yaml
plugins:
  - name: openapi
    enabled: true
```

**Creates endpoints:**
- `GET /openapi` - Scalar UI for API documentation
- `GET /openapi.json` - Dynamic OpenAPI 3.0 specification

### Benchmark Plugin

```yaml
plugins:
  - name: benchmark
    enabled: true  # Enable for CLI command
```

**CLI Command:**
```bash
gorest benchmark
```

Runs performance benchmarks with varying concurrency and data sizes.

## Testing Plugins

### Unit Testing

```go
func TestMyPlugin_Handler(t *testing.T) {
    // Initialize plugin
    p := NewPlugin().(*MyPlugin)
    cfg := map[string]interface{}{
        "my_config": "test_value",
    }
    p.Initialize(cfg)

    // Create test app
    app := fiber.New()
    app.Use(p.Handler())
    app.Get("/test", func(c *fiber.Ctx) error {
        return c.SendString("OK")
    })

    // Test request
    req := httptest.NewRequest("GET", "/test", nil)
    resp, _ := app.Test(req)

    // Verify
    if resp.StatusCode != 200 {
        t.Errorf("Expected 200, got %d", resp.StatusCode)
    }

    if resp.Header.Get("X-My-Header") != "test_value" {
        t.Error("Header not set correctly")
    }
}
```

### Integration Testing

```go
func TestPluginIntegration(t *testing.T) {
    // Load config
    cfg := &config.Config{
        Plugins: []config.PluginConfig{
            {
                Name:    "myplugin",
                Enabled: true,
                Config: map[string]interface{}{
                    "my_config": "value",
                },
            },
        },
    }

    // Load plugins
    registry, err := pluginloader.LoadPlugins(cfg.Plugins, "1.0.0")
    if err != nil {
        t.Fatal(err)
    }

    // Test plugin exists
    p, exists := registry.Get("myplugin")
    if !exists {
        t.Fatal("Plugin not loaded")
    }

    if p.Name() != "myplugin" {
        t.Errorf("Expected 'myplugin', got '%s'", p.Name())
    }
}
```

## Best Practices

### ✅ Do

- **Use `init()` for registration** - Automatic, clean, and idiomatic
- **Validate configuration** - Return errors from `Initialize()` if config is invalid
- **Use environment variables** - For secrets and environment-specific config
- **Implement `EndpointSetup`** - When creating custom endpoints
- **Keep plugins focused** - One responsibility per plugin
- **Document your plugin** - Add README.md in plugin directory

### ❌ Don't

- **Don't block in Handler()** - Keep middleware fast, use goroutines for async work
- **Don't panic** - Return errors instead
- **Don't hardcode values** - Use configuration instead
- **Don't skip initialization** - Always validate config in `Initialize()`
- **Don't modify request body** - Unless that's the plugin's purpose

## Common Patterns

### Pattern 1: Database Access

```go
type MyPlugin struct {
    db database.Database
}

func (p *MyPlugin) Initialize(cfg map[string]interface{}) error {
    if db, ok := cfg["database"].(database.Database); ok {
        p.db = db
    }
    return nil
}

func (p *MyPlugin) Handler() fiber.Handler {
    return func(c *fiber.Ctx) error {
        // Use database
        if p.db != nil {
            // Query database
        }
        return c.Next()
    }
}
```

### Pattern 2: Context Injection

```go
func (p *MyPlugin) Handler() fiber.Handler {
    return func(c *fiber.Ctx) error {
        // Add to Fiber Locals (available in route handlers)
        c.Locals("my_data", someValue)

        // Or modify the Go context
        ctx := context.WithValue(c.Context(), "my_key", someValue)
        c.SetUserContext(ctx)

        return c.Next()
    }
}
```

### Pattern 3: Conditional Middleware

```go
func (p *MyPlugin) Handler() fiber.Handler {
    return func(c *fiber.Ctx) error {
        // Skip for certain paths
        if c.Path() == "/status" {
            return c.Next()
        }

        // Apply logic
        // ...

        return c.Next()
    }
}
```

## Project Structure

```
yourapp/
├── plugins/
│   ├── myplugin/
│   │   ├── myplugin.go      # Plugin implementation
│   │   ├── myplugin_test.go # Unit tests
│   │   └── README.md        # Plugin documentation
│   └── ...
├── main.go                  # App entry point
├── gorest.yaml             # Configuration
└── .env                    # Environment variables
```

## See Also

- `/plugins/` - Built-in plugin implementations
- `/plugin/plugin.go` - Plugin interfaces
- `/pluginloader/loader.go` - Plugin loader implementation
- `/examples/basic-api/plugins/` - Custom plugin examples
- [HOOKS.md](HOOKS.md) - Business logic hooks system
