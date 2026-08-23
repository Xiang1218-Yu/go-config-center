// Command demo exercises the config-center client SDK against a running server.
// Run: go run ./cmd/demo -server http://localhost:18099 -token <token>
// It seeds a config, reads it back, watches for changes, and prints the result.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"config-center/internal/client"
)

func main() {
	var (
		server = flag.String("server", "http://localhost:18099", "config-center base URL")
		token  = flag.String("token", "", "API token")
		cache  = flag.String("cache", "/tmp/cc-sdk-cache", "local cache directory")
		appID  = flag.String("app", "myapp", "app id to read")
		env    = flag.String("env", "dev", "env to read")
	)
	flag.Parse()

	c, err := client.New(client.Options{
		BaseURL:  *server,
		Token:    *token,
		CacheDir: *cache,
		CacheTTL: 5 * time.Minute,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	go c.Watch(ctx, *appID, *env)

	// Read a key. On first run the server may not have it; treat 404 as setup.
	if v, err := c.Get(ctx, *appID, *env, "db_host"); err != nil {
		fmt.Printf("get db_host: %v\n", err)
	} else {
		fmt.Printf("db_host = %s (v%d)\n", v.Value, v.Version)
	}

	// Fetch the whole bundle.
	all, err := c.GetAll(ctx, *appID, *env)
	if err != nil {
		fmt.Printf("get all: %v\n", err)
	} else {
		fmt.Printf("bundle has %d keys\n", len(all))
		for k, v := range all {
			fmt.Printf("  %s = %s\n", k, v.Value)
		}
	}

	// Give the watch loop a moment to potentially pick up a change.
	time.Sleep(3 * time.Second)
	fmt.Println("done")
}
