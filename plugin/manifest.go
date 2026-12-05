package plugin

import (
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// Manifest is what a plugin declares about itself before it is initialized.
// The loader checks it against the running core and the other enabled plugins,
// so an incompatible plugin fails at boot with a reason instead of at the
// first request with a nil pointer.
type Manifest struct {
	// Version is the plugin's own semver, with or without a leading "v".
	Version string

	// GoREST is the range of core versions the plugin supports, written as
	// space-separated comparisons that must all hold: ">=0.8.0 <0.9.0". An
	// empty range accepts any core.
	GoREST string

	// Dependencies are the names of plugins that must be enabled and
	// initialized first. They are merged with PluginDependencies.
	Dependencies []string

	// WriteRoutes lists the mutating routes the plugin mounts. A write route
	// that is meant to be reachable without an RBAC guard (a webhook, a public
	// form) must be listed here with Public set, or the loader reports it.
	WriteRoutes []Route
}

// Route identifies one mounted route. Path is relative to the router the
// plugin receives in SetupEndpoints, exactly as the plugin registers it.
type Route struct {
	Method string
	Path   string
	Public bool
}

// ManifestProvider is implemented by plugins that publish a Manifest. It is
// optional in v0.8 and becomes required once the plugin registry ships.
type ManifestProvider interface {
	Manifest() Manifest
}

// CheckCompatibility reports whether core version v satisfies the manifest's
// GoREST range. A development build ("dev", "", or anything that is not
// semver) is accepted: refusing it would make every local checkout of core
// unable to load any plugin.
func (m Manifest) CheckCompatibility(v string) error {
	if strings.TrimSpace(m.GoREST) == "" {
		return nil
	}
	cv := canonical(v)
	if cv == "" {
		return nil
	}
	ok, err := satisfies(cv, m.GoREST)
	if err != nil {
		return fmt.Errorf("invalid GoREST range %q: %w", m.GoREST, err)
	}
	if !ok {
		return fmt.Errorf("requires GoREST %s, running %s", m.GoREST, v)
	}
	return nil
}

func canonical(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !semver.IsValid(v) {
		return ""
	}
	return v
}

func satisfies(v, constraint string) (bool, error) {
	for _, term := range strings.Fields(constraint) {
		op, ver := splitOperator(term)
		want := canonical(ver)
		if want == "" {
			return false, fmt.Errorf("%q is not a semantic version", ver)
		}
		// A prerelease of the next version must satisfy "<next": v0.8.0-rc.1
		// is meant to load plugins built for ">=0.8.0 <0.9.0".
		c := semver.Compare(v, want)
		if semver.Prerelease(v) != "" && semver.Prerelease(want) == "" &&
			semver.Compare(semver.Canonical(strings.TrimSuffix(v, semver.Prerelease(v))), want) == 0 {
			c = 0
		}
		var ok bool
		switch op {
		case ">=":
			ok = c >= 0
		case ">":
			ok = c > 0
		case "<=":
			ok = c <= 0
		case "<":
			ok = c < 0
		case "=", "":
			ok = c == 0
		default:
			return false, fmt.Errorf("unknown operator %q", op)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func splitOperator(term string) (string, string) {
	for _, op := range []string{">=", "<=", ">", "<", "="} {
		if strings.HasPrefix(term, op) {
			return op, term[len(op):]
		}
	}
	return "", term
}
