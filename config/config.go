// Package config loads the config-center server's own runtime configuration
// from environment variables with sensible defaults. It is the only place
// that knows how the server is parameterized; all other packages consume the
// resolved Config struct.
package config

import (
	"os"
	"strconv"
	"strings"
)

// Config is the resolved server configuration. It is immutable for the
// process lifetime once loaded.
type Config struct {
	Port            string
	DataDir         string
	PersistInterval int // seconds between background disk saves; 0 disables periodic saves (shutdown still flushes)
	DefaultToken    string
	EnableAuth      bool
	ReadTimeout     int // seconds
	WriteTimeout    int // seconds
	LongPollTimeout int // seconds a watch request holds before returning
}

// Default returns a Config populated with built-in defaults.
func Default() Config {
	return Config{
		Port:            "8080",
		DataDir:         "./data",
		PersistInterval: 0,
		DefaultToken:    "",
		EnableAuth:      true,
		ReadTimeout:     15,
		WriteTimeout:    60,
		LongPollTimeout: 30,
	}
}

// FromEnv returns Default() overlaid with environment variable overrides.
// Unknown or malformed values are ignored (defaults kept) rather than fatal —
// the server should boot under partial configuration.
func FromEnv() Config {
	c := Default()
	if v := os.Getenv("CC_PORT"); v != "" {
		c.Port = v
	}
	if v := os.Getenv("CC_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("CC_DEFAULT_TOKEN"); v != "" {
		c.DefaultToken = v
	}
	if v := os.Getenv("CC_PERSIST_INTERVAL"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			c.PersistInterval = n
		}
	}
	if v := os.Getenv("CC_ENABLE_AUTH"); v != "" {
		c.EnableAuth = strings.EqualFold(v, "true") || v == "1"
	}
	if v := os.Getenv("CC_READ_TIMEOUT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.ReadTimeout = n
		}
	}
	if v := os.Getenv("CC_WRITE_TIMEOUT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.WriteTimeout = n
		}
	}
	if v := os.Getenv("CC_LONGPOLL_TIMEOUT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.LongPollTimeout = n
		}
	}
	return c
}

// Flags carries parsed command-line flags from main.go. main merges Flags into
// a Config before starting the server (flags win over env).
type Flags struct {
	Port    string
	DataDir string
	NoAuth  bool
}

// Apply overlays non-zero flag values onto the given Config. Empty string
// fields mean "not set"; NoAuth is an explicit signal that disables auth.
func (f Flags) Apply(c Config) Config {
	out := c
	if f.Port != "" {
		out.Port = f.Port
	}
	if f.DataDir != "" {
		out.DataDir = f.DataDir
	}
	if f.NoAuth {
		out.EnableAuth = false
	}
	return out
}
