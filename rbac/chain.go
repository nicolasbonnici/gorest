package rbac

import (
	"reflect"

	"github.com/gofiber/fiber/v3"

	"github.com/nicolasbonnici/gorest/database"
)

// ChainConfig is the part of a plugin's config the route chains need.
type ChainConfig struct {
	// AuthMiddleware resolves the caller's identity. Without it no request can
	// present one, so WriteChain denies every mutation rather than waving it
	// through.
	AuthMiddleware fiber.Handler
	RoleHierarchy  map[string][]string
	SuperuserRole  string
	WriteRoles     []string
}

// WriteChain is the middleware every mutating plugin route carries: resolve
// the identity, load its roles, demand one, then demand a write role. With no
// WriteRoles it demands only an authenticated caller.
func WriteChain(db database.Database, cfg ChainConfig) []fiber.Handler {
	chain := ReadChain(cfg)
	chain = append(chain, RoleLoader(db, cfg.RoleHierarchy), RequireAuthenticated())
	if len(cfg.WriteRoles) > 0 || cfg.SuperuserRole != "" {
		chain = append(chain, RequireAnyRole(cfg.RoleHierarchy, cfg.SuperuserRole, cfg.WriteRoles...))
	}
	return chain
}

// ReadChain mounts only the identity resolver, so a public read still knows
// who is asking when a token happens to be present.
func ReadChain(cfg ChainConfig) []fiber.Handler {
	if cfg.AuthMiddleware != nil {
		return []fiber.Handler{cfg.AuthMiddleware}
	}
	return nil
}

// Guard marks a plugin's own authorisation middleware as a guard, so the
// loader's route check accepts the routes it protects. Use it only for a
// handler that rejects unauthorised callers itself.
//
//go:noinline // see RequireAnyRole
func Guard(h fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		return h(c)
	}
}

// guardCode holds the code pointers of the closures the guard constructors
// return. Every closure built from one function literal shares its code
// pointer, so comparing it identifies a guard whatever its arguments were.
var guardCode = map[uintptr]bool{
	codeOf(RequireAuthenticated()):                      true,
	codeOf(RequireAnyRole(nil, "")):                     true,
	codeOf(Guard(func(fiber.Ctx) error { return nil })): true,
}

func codeOf(h fiber.Handler) uintptr {
	return reflect.ValueOf(h).Pointer()
}

// IsGuard reports whether h rejects callers that lack an identity or a role:
// RequireAuthenticated, RequireRole, RequireAnyRole, or a handler wrapped in
// Guard.
func IsGuard(h fiber.Handler) bool {
	if h == nil {
		return false
	}
	return guardCode[codeOf(h)]
}
