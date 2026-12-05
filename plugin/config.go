package plugin

import (
	"encoding/json"
	"fmt"

	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest/auth/jwt"
	authmiddleware "github.com/nicolasbonnici/gorest/auth/middleware"
	"github.com/nicolasbonnici/gorest/config"
	"github.com/nicolasbonnici/gorest/database"
)

// Keys the loader injects into every plugin's config map. Plugins read them
// through these constants, never through string literals: before v0.8 core
// injected "pagination_max_limit" while nine plugins read
// "max_pagination_limit", so the host's limit never reached any of them.
const (
	ConfigKeyDatabase           = "database"
	ConfigKeyAppConfig          = "config"
	ConfigKeyPaginationLimit    = "pagination_limit"
	ConfigKeyMaxPaginationLimit = "max_pagination_limit"
	ConfigKeyPaginationCount    = "pagination_count"
	ConfigKeyServerScheme       = "server_scheme"
	ConfigKeyServerHost         = "server_host"
	ConfigKeyServerPort         = "server_port"
)

// Env is what the host hands a plugin besides the plugin's own settings.
type Env struct {
	DB        database.Database
	AppConfig *config.Config
	Deps      map[string]Plugin
	Version   string
}

// AuthMiddleware returns a handler that resolves the caller's identity from a
// bearer token when the host enables auth, and nil when it does not. Pass it
// as rbac.ChainConfig.AuthMiddleware; with nil, WriteChain denies every
// mutation, which is the safe answer for a host with no way to log in.
func (e Env) AuthMiddleware() fiber.Handler {
	if e.AppConfig == nil || !e.AppConfig.Auth.Enabled || e.DB == nil {
		return nil
	}
	return authmiddleware.OptionalAuthMiddleware(jwt.NewService(e.AppConfig.Auth.JWTSecret, e.AppConfig.Auth.JWTTTL), e.DB)
}

// Validator is required of every config type passed to DecodeConfig, so a
// plugin cannot start on a config nobody checked.
type Validator interface {
	Validate() error
}

// Defaulter is optional. DecodeConfig calls SetDefaults on the zero value
// before decoding, so a key the host leaves out keeps its default and a key
// the host sets overrides it.
type Defaulter interface {
	SetDefaults()
}

// DecodeConfig turns the map a plugin receives in Initialize into a typed,
// validated config plus the host environment.
//
// The plugin's own keys are decoded through their `json` tags. A value of the
// wrong type is an error that names the key, where the `.(int)` assertions it
// replaces silently fell back to a default: a YAML `max_depth: "5"` used to
// mean 5 in one plugin and 0 in the next.
func DecodeConfig[T any, PT interface {
	*T
	Validator
}](raw map[string]any) (*T, Env, error) {
	env, rest := splitEnv(raw)

	cfg := new(T)
	if d, ok := any(cfg).(Defaulter); ok {
		d.SetDefaults()
	}

	if len(rest) > 0 {
		b, err := json.Marshal(rest)
		if err != nil {
			return nil, env, fmt.Errorf("encode plugin config: %w", err)
		}
		if err := json.Unmarshal(b, cfg); err != nil {
			return nil, env, fmt.Errorf("decode plugin config: %w", err)
		}
	}

	if err := PT(cfg).Validate(); err != nil {
		return nil, env, fmt.Errorf("invalid plugin config: %w", err)
	}
	return cfg, env, nil
}

// splitEnv separates the host-provided values, which are Go objects with no
// JSON form, from the plugin's own settings.
func splitEnv(raw map[string]any) (Env, map[string]any) {
	var env Env
	rest := make(map[string]any, len(raw))
	for k, v := range raw {
		switch k {
		case ConfigKeyDatabase:
			env.DB, _ = v.(database.Database)
		case ConfigKeyAppConfig:
			env.AppConfig, _ = v.(*config.Config)
		case ConfigKeyDependencies:
			env.Deps, _ = v.(map[string]Plugin)
		case ConfigKeyVersion:
			env.Version, _ = v.(string)
		default:
			if isJSONValue(v) {
				rest[k] = v
			}
		}
	}
	return env, rest
}

// isJSONValue drops the Go objects the loader injects for specific plugins
// (the plugin registry for openapi, for instance) so they do not make the
// whole config fail to encode.
func isJSONValue(v any) bool {
	_, err := json.Marshal(v)
	return err == nil
}
