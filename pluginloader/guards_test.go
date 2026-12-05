package pluginloader

import (
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/nicolasbonnici/gorest/config"
	"github.com/nicolasbonnici/gorest/plugin"
	"github.com/nicolasbonnici/gorest/rbac"
	"github.com/nicolasbonnici/gorest/router"
)

type routesPlugin struct {
	mockPlugin
	setup    func(r fiber.Router)
	manifest *plugin.Manifest
}

func (p *routesPlugin) SetupEndpoints(r fiber.Router) error {
	p.setup(r)
	return nil
}

type manifestRoutesPlugin struct{ routesPlugin }

func (p *manifestRoutesPlugin) Manifest() plugin.Manifest { return *p.manifest }

func ok(c fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) }

func registryWith(p plugin.Plugin) *plugin.PluginRegistry {
	r := plugin.NewPluginRegistry()
	r.Register(p)
	return r
}

func strict(t *testing.T) {
	t.Helper()
	prev := StrictWriteGuards
	StrictWriteGuards = true
	t.Cleanup(func() { StrictWriteGuards = prev })
}

func TestWriteGuards_StrictByDefault(t *testing.T) {
	if !StrictWriteGuards {
		t.Fatal("v0.8.0 refuses unguarded plugin write routes by default")
	}
}

func TestWriteGuards_UnguardedRouteFailsWhenStrict(t *testing.T) {
	strict(t)
	p := &routesPlugin{mockPlugin: mockPlugin{name: "leaky"}, setup: func(r fiber.Router) {
		r.Get("/things", ok)
		r.Post("/things", ok)
	}}
	app := fiber.New()

	err := SetupPluginEndpoints(registryWith(p), app, app.Group("/v1"))
	if err == nil {
		t.Fatal("expected an error for an unguarded POST")
	}
	if !strings.Contains(err.Error(), "POST /v1/things") {
		t.Errorf("error should name the route, got %v", err)
	}
	if strings.Contains(err.Error(), "GET") {
		t.Errorf("reads must not be reported, got %v", err)
	}
}

func TestWriteGuards_UnguardedRouteOnlyWarnsWhenOptedOut(t *testing.T) {
	prev := StrictWriteGuards
	StrictWriteGuards = false
	t.Cleanup(func() { StrictWriteGuards = prev })
	p := &routesPlugin{mockPlugin: mockPlugin{name: "leaky"}, setup: func(r fiber.Router) {
		r.Delete("/things/:id", ok)
	}}
	app := fiber.New()

	if err := SetupPluginEndpoints(registryWith(p), app, app); err != nil {
		t.Fatalf("with StrictWriteGuards off it warns, it does not fail: %v", err)
	}
}

func TestWriteGuards_AcceptsCoreChains(t *testing.T) {
	strict(t)
	db := &mockDatabase{}
	p := &routesPlugin{mockPlugin: mockPlugin{name: "guarded"}, setup: func(r fiber.Router) {
		write := rbac.WriteChain(db, rbac.ChainConfig{SuperuserRole: "admin", WriteRoles: []string{"writer"}})
		router.Mount(r.Post, "/things", write, ok)
		router.Mount(r.Put, "/things/:id", rbac.WriteChain(db, rbac.ChainConfig{}), ok)
		r.Patch("/things/:id", rbac.RequireRole(nil, "admin", "editor"), ok)
		r.Delete("/things/:id", rbac.Guard(func(c fiber.Ctx) error { return c.Next() }), ok)
	}}
	app := fiber.New()

	if err := SetupPluginEndpoints(registryWith(p), app, app.Group("/v1")); err != nil {
		t.Fatalf("guarded routes were reported: %v", err)
	}
}

func TestWriteGuards_AcceptsGuardOnGroup(t *testing.T) {
	strict(t)
	p := &routesPlugin{mockPlugin: mockPlugin{name: "grouped"}, setup: func(r fiber.Router) {
		admin := r.Group("/admin", rbac.RequireAuthenticated())
		admin.Post("/things", ok)
	}}
	app := fiber.New()

	if err := SetupPluginEndpoints(registryWith(p), app, app); err != nil {
		t.Fatalf("a guard mounted on the group covers its routes: %v", err)
	}
}

func TestWriteGuards_GroupGuardDoesNotCoverSiblings(t *testing.T) {
	strict(t)
	p := &routesPlugin{mockPlugin: mockPlugin{name: "grouped"}, setup: func(r fiber.Router) {
		r.Group("/admin", rbac.RequireAuthenticated()).Post("/things", ok)
		r.Post("/administrators", ok)
	}}
	app := fiber.New()

	err := SetupPluginEndpoints(registryWith(p), app, app)
	if err == nil || !strings.Contains(err.Error(), "POST /administrators") {
		t.Fatalf("a prefix match is by path segment, got %v", err)
	}
}

func TestWriteGuards_ManifestPublicRoute(t *testing.T) {
	strict(t)
	p := &manifestRoutesPlugin{routesPlugin{
		mockPlugin: mockPlugin{name: "webhook"},
		setup:      func(r fiber.Router) { r.Post("/hooks/stripe", ok) },
		manifest: &plugin.Manifest{WriteRoutes: []plugin.Route{
			{Method: "post", Path: "/hooks/stripe", Public: true},
		}},
	}}
	app := fiber.New()

	if err := SetupPluginEndpoints(registryWith(p), app, app.Group("/v1")); err != nil {
		t.Fatalf("a route declared public must not be reported: %v", err)
	}
}

func TestWriteGuards_OnlyChecksTheRoutesEachPluginAdded(t *testing.T) {
	strict(t)
	app := fiber.New()
	app.Post("/host-owned", ok)
	p := &routesPlugin{mockPlugin: mockPlugin{name: "clean"}, setup: func(r fiber.Router) {
		r.Get("/things", ok)
	}}

	if err := SetupPluginEndpoints(registryWith(p), app, app); err != nil {
		t.Fatalf("routes the host registered are not the plugin's: %v", err)
	}
}

type versionedPlugin struct {
	mockPlugin
	manifest plugin.Manifest
}

func (p *versionedPlugin) Manifest() plugin.Manifest { return p.manifest }

func TestLoadPlugins_ManifestDependenciesAreEnforced(t *testing.T) {
	RegisterPluginFactory("needs-base", func() plugin.Plugin {
		return &versionedPlugin{mockPlugin: mockPlugin{name: "needs-base"},
			manifest: plugin.Manifest{Dependencies: []string{"base-missing"}}}
	})

	_, err := LoadPlugins([]config.PluginConfig{{Name: "needs-base", Enabled: true}}, "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "base-missing") {
		t.Fatalf("expected a missing dependency error, got %v", err)
	}
}

func TestLoadPlugins_ManifestDependencyOrder(t *testing.T) {
	var order []string
	RegisterPluginFactory("m-base", func() plugin.Plugin {
		return &orderPlugin{mockPlugin: mockPlugin{name: "m-base"}, order: &order}
	})
	RegisterPluginFactory("m-child", func() plugin.Plugin {
		return &orderManifestPlugin{orderPlugin{mockPlugin: mockPlugin{name: "m-child"}, order: &order}}
	})

	_, err := LoadPlugins([]config.PluginConfig{
		{Name: "m-child", Enabled: true},
		{Name: "m-base", Enabled: true},
	}, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "m-base,m-child" {
		t.Fatalf("dependency must initialize first, got %v", order)
	}
}

type orderPlugin struct {
	mockPlugin
	order *[]string
}

func (p *orderPlugin) Initialize(map[string]any) error {
	*p.order = append(*p.order, p.name)
	return nil
}

type orderManifestPlugin struct{ orderPlugin }

func (p *orderManifestPlugin) Manifest() plugin.Manifest {
	return plugin.Manifest{Dependencies: []string{"m-base"}}
}

func TestInjectSharedConfig_PluginValueWins(t *testing.T) {
	appConfig := &config.Config{}
	appConfig.Pagination.DefaultLimit = 20
	appConfig.Pagination.MaxLimit = 100

	enriched := InjectSharedConfig([]config.PluginConfig{{
		Name: "taxonomy", Enabled: true,
		Config: map[string]any{plugin.ConfigKeyPaginationLimit: 5},
	}}, &mockDatabase{}, appConfig, nil)

	got := enriched[0].Config
	if got[plugin.ConfigKeyPaginationLimit] != 5 {
		t.Errorf("the plugin's own pagination_limit was overwritten: %v", got[plugin.ConfigKeyPaginationLimit])
	}
	if got[plugin.ConfigKeyMaxPaginationLimit] != 100 {
		t.Errorf("a missing key must be filled from the host: %v", got[plugin.ConfigKeyMaxPaginationLimit])
	}
}
