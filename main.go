// Command config-center is the entry point for the lightweight configuration
// center. It parses flags, resolves configuration, constructs the server and
// runs it until interrupted. main.go is intentionally minimal: wiring lives
// in internal/server.
package main

import (
	"context"
	"flag"
	"log"
	"os"

	"config-center/config"
	"config-center/internal/server"
)

func main() {
	var (
		port    = flag.String("port", "", "listen port (overrides CC_PORT; default 8080)")
		dataDir = flag.String("data", "", "data directory for snapshots (overrides CC_DATA_DIR; default ./data)")
		noAuth  = flag.Bool("no-auth", false, "disable API token authentication")
	)
	flag.Parse()

	cfg := config.Flags{Port: *port, DataDir: *dataDir, NoAuth: *noAuth}.Apply(config.FromEnv())

	srv, err := server.New(cfg)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		log.Printf("server exited: %v", err)
		os.Exit(1)
	}
}
