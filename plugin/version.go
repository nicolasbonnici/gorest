package plugin

import "runtime/debug"

// ModuleVersion returns the version of module path linked into the running
// binary, so a manifest can report the tag it was built from without a
// constant to keep in step with the release script. It returns "dev" for the
// main module, a go.work or replace checkout, or a binary without build info.
func ModuleVersion(path string) string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Path == path {
		return "dev"
	}
	for _, dep := range info.Deps {
		if dep.Path != path {
			continue
		}
		if dep.Replace != nil || dep.Version == "" || dep.Version == "(devel)" {
			return "dev"
		}
		return dep.Version
	}
	return "dev"
}
