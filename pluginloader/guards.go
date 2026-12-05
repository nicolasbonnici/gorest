package pluginloader

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest/logger"
	"github.com/nicolasbonnici/gorest/plugin"
	"github.com/nicolasbonnici/gorest/rbac"
)

// StrictWriteGuards makes an unguarded plugin write route a boot failure. The
// v0.8 release candidates only warned; a host that still has to boot a
// non-compliant plugin can set it to false, and gets the warnings back.
var StrictWriteGuards = true

var writeMethods = map[string]bool{
	fiber.MethodPost:   true,
	fiber.MethodPut:    true,
	fiber.MethodPatch:  true,
	fiber.MethodDelete: true,
}

type routeKey struct {
	method   string
	path     string
	handlers uintptr
}

func keyOf(r fiber.Route) routeKey {
	return routeKey{method: r.Method, path: r.Path, handlers: reflect.ValueOf(r.Handlers).Pointer()}
}

func routeKeys(app *fiber.App) map[routeKey]bool {
	keys := make(map[routeKey]bool)
	for _, r := range app.GetRoutes() {
		keys[keyOf(r)] = true
	}
	return keys
}

// checkWriteGuards inspects the routes p registered (those absent from
// before) and reports every write route that no RBAC guard covers.
func checkWriteGuards(p plugin.Plugin, app *fiber.App, router fiber.Router, before map[routeKey]bool) error {
	public := publicRoutes(p, router)

	// GetRoutes(true) leaves out middleware mounted with Use. The difference
	// is the middleware, which covers every route under its path prefix.
	nonUse := make(map[routeKey]bool)
	for _, r := range app.GetRoutes(true) {
		nonUse[keyOf(r)] = true
	}
	var guardedPrefixes []string
	for _, r := range app.GetRoutes() {
		if !nonUse[keyOf(r)] && hasGuard(r.Handlers) {
			guardedPrefixes = append(guardedPrefixes, r.Path)
		}
	}

	var unguarded []string
	seen := make(map[string]bool)
	for _, r := range app.GetRoutes(true) {
		k := keyOf(r)
		if before[k] || !writeMethods[r.Method] {
			continue
		}
		id := r.Method + " " + r.Path
		if seen[id] || public[id] || hasGuard(r.Handlers) || underPrefix(r.Path, guardedPrefixes) {
			continue
		}
		seen[id] = true
		unguarded = append(unguarded, id)
	}

	if len(unguarded) == 0 {
		return nil
	}
	if StrictWriteGuards {
		return fmt.Errorf("plugin '%s' mounts write routes without an RBAC guard: %s",
			p.Name(), strings.Join(unguarded, ", "))
	}
	for _, id := range unguarded {
		logger.Log.Warn("Plugin write route has no RBAC guard; StrictWriteGuards is off, so it is allowed",
			"plugin", p.Name(), "route", id,
			"fix", "mount it behind rbac.WriteChain, or declare it Public in the plugin manifest")
	}
	return nil
}

func hasGuard(handlers []fiber.Handler) bool {
	for _, h := range handlers {
		if rbac.IsGuard(h) {
			return true
		}
	}
	return false
}

func underPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		prefix = strings.TrimRight(prefix, "/")
		if prefix == "" || path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// publicRoutes resolves the routes p's manifest declares public to the full
// paths Fiber records, which carry the prefix of the group p was given.
func publicRoutes(p plugin.Plugin, router fiber.Router) map[string]bool {
	public := make(map[string]bool)
	mp, ok := p.(plugin.ManifestProvider)
	if !ok {
		return public
	}
	prefix := ""
	if g, ok := router.(*fiber.Group); ok {
		prefix = strings.TrimRight(g.Prefix, "/")
	}
	for _, r := range mp.Manifest().WriteRoutes {
		if !r.Public {
			continue
		}
		path := r.Path
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		public[strings.ToUpper(r.Method)+" "+prefix+path] = true
	}
	return public
}
