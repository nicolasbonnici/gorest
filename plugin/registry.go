package plugin

import (
	"context"
	"errors"
	"fmt"
)

// PluginRegistry holds initialized plugins in initialization order. Plugins
// are NOT automatically applied; the host mounts their middleware and routes.
type PluginRegistry struct {
	plugins map[string]Plugin
	order   []string
}

func NewPluginRegistry() *PluginRegistry {
	return &PluginRegistry{
		plugins: make(map[string]Plugin),
	}
}

func (r *PluginRegistry) Register(plugin Plugin) {
	name := plugin.Name()
	if _, exists := r.plugins[name]; !exists {
		r.order = append(r.order, name)
	}
	r.plugins[name] = plugin
}

func (r *PluginRegistry) Get(name string) (Plugin, bool) {
	plugin, exists := r.plugins[name]
	return plugin, exists
}

func (r *PluginRegistry) GetAll() map[string]Plugin {
	return r.plugins
}

// Ordered returns the plugins in the order they were registered, which the
// loader makes the dependency order.
func (r *PluginRegistry) Ordered() []Plugin {
	out := make([]Plugin, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.plugins[name])
	}
	return out
}

// Close calls Close on every plugin that implements Closer, in reverse
// registration order, and keeps going past failures so one stuck plugin does
// not stop the others from flushing.
func (r *PluginRegistry) Close(ctx context.Context) error {
	var errs []error
	for i := len(r.order) - 1; i >= 0; i-- {
		c, ok := r.plugins[r.order[i]].(Closer)
		if !ok {
			continue
		}
		if err := c.Close(ctx); err != nil {
			errs = append(errs, fmt.Errorf("close plugin '%s': %w", r.order[i], err))
		}
	}
	return errors.Join(errs...)
}
