package serve_test

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tphakala/ruori/envconfig"
	"github.com/tphakala/ruori/serve"
)

// exampleCtx is context.Background() in a program.
var exampleCtx = context.Background()

// A server that picks its transport from the environment.
func Example() {
	var transport, addr, socket string
	opts := &serve.HTTPOptions{}
	err := envconfig.Load(os.Getenv, func(e *envconfig.Env) {
		transport = e.OneOf("INVENTORY_TRANSPORT", "stdio", "stdio", "http", "unix")
		addr = e.String("INVENTORY_HTTP_ADDR", "127.0.0.1:8080")
		socket = e.String("INVENTORY_SOCKET", "/run/inventory/mcp.sock")
		opts.Token = e.Token("INVENTORY_HTTP_TOKEN")
	})
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(exampleCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	server := mcp.NewServer(&mcp.Implementation{Name: "inventory", Version: "v1.0.0"}, nil)
	opts.Server = func(*http.Request) *mcp.Server { return server }
	switch transport {
	case "http":
		err = serve.HTTP(ctx, addr, opts)
	case "unix":
		err = serve.Unix(ctx, socket, opts)
	default:
		err = serve.Stdio(ctx, server, nil)
	}
	if err != nil {
		log.Print(err)
	}
}
