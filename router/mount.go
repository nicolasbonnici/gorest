// Package router holds routing helpers shared by GoREST plugins.
package router

import "github.com/gofiber/fiber/v3"

// Register is the signature of fiber.Router's per-method functions, such as
// router.Post or router.Delete.
type Register func(path string, handler any, handlers ...any) fiber.Router

// Mount registers h at the end of chain. Fiber v3 takes the first handler
// positionally and the rest variadically, and runs them in the order given, so
// the guards have to be spliced in ahead of the handler here rather than by
// the caller.
func Mount(register Register, path string, chain []fiber.Handler, h fiber.Handler) fiber.Router {
	all := make([]any, 0, len(chain)+1)
	for _, m := range chain {
		all = append(all, m)
	}
	all = append(all, h)
	return register(path, all[0], all[1:]...)
}
