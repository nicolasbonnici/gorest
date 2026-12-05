package plugin

import (
	"context"

	"github.com/gofiber/fiber/v3"
)

const (
	ConfigKeyDependencies = "__dependencies"
	ConfigKeyVersion      = "__version"
)

// Plugin is the whole required contract. Everything else a plugin can do is an
// optional interface the loader discovers with a type assertion, so a plugin
// that has no middleware, routes or shutdown work implements none of it.
type Plugin interface {
	Name() string

	Initialize(config map[string]any) error
}

// Middleware is implemented by plugins that contribute a global handler. It
// used to be part of Plugin, and 14 of 15 implementations returned a no-op.
type Middleware interface {
	Handler() fiber.Handler
}

type EndpointSetup interface {
	SetupEndpoints(router fiber.Router) error
}

// Closer is implemented by plugins that hold resources past a request: a
// buffer to flush, a ticker to stop, a connection to release. The loader calls
// Close in reverse initialization order, so a plugin can still use its
// dependencies while it shuts down.
type Closer interface {
	Close(ctx context.Context) error
}

type Command interface {
	Name() string
	Description() string
	Run(ctx *CommandContext) *CommandResult
}

type CommandContext struct {
	Config any

	Args []string

	ProgressCallback func(message string)
}

type CommandResult struct {
	Success bool

	Error error

	FilesCreated []string

	FilesModified []string

	Message string
}

type CommandProvider interface {
	Commands() []Command
}

type MigrationProvider interface {
	// MigrationSource returns a migration source for this plugin
	// The source name should match the plugin name
	// Returns any to avoid circular dependency with migrations package
	// Actual type should be migrations.MigrationSource
	MigrationSource() any

	// MigrationDependencies returns list of sources this plugin depends on
	// Example: ["app", "users-plugin"]
	// Ensures migrations run in correct order
	// Return nil or empty slice if no dependencies
	MigrationDependencies() []string
}

// PluginDependencies is an optional interface for plugins that depend on other plugins.
// Dependencies must be declared by their plugin name (matching Plugin.Name()).
// The plugin loader ensures:
//   - All dependencies are registered and enabled
//   - Dependencies are initialized before dependent plugins
//   - Circular dependencies are detected and rejected
//   - Dependencies are injected via Initialize() config under ConfigKeyDependencies
//
// A plugin that implements ManifestProvider declares its dependencies there
// instead; the loader reads both.
type PluginDependencies interface {
	Dependencies() []string
}

type OpenAPIProvider interface {
	GetOpenAPIResources() []OpenAPIResource
}

type OpenAPIResource struct {
	Name            string
	PluralName      string
	BasePath        string
	Tags            []string
	ResponseModel   any
	CreateModel     any
	UpdateModel     any
	Description     string
	ListQueryParams []QueryParam
}

// QueryParam describes a single query parameter for OpenAPI documentation.
type QueryParam struct {
	Name        string
	Description string
	Required    bool
	Type        string // "string", "integer", "boolean"
}
