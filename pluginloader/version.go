package pluginloader

import (
	"sync"

	"github.com/nicolasbonnici/gorest/plugin"
)

// CoreVersion returns the version of the gorest module linked into the
// running binary. Inside the gorest repository, in a go.work workspace, or
// with a replace directive there is no release version and it returns "dev",
// which every manifest accepts.
var CoreVersion = sync.OnceValue(func() string {
	return plugin.ModuleVersion("github.com/nicolasbonnici/gorest")
})
