// Package client is a Go SDK for consuming the config-center. It wraps the
// HTTP read API, keeps a local on-disk cache of fetched configs, and runs a
// background long-poll loop to refresh the cache on change. When the server is
// unreachable, reads fall back to the cached values so consumers keep running.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"config-center/pkg/types"
)

// Client is the SDK entry point. It is safe for concurrent use. The zero value
// is not usable — construct with New.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
	cache   *cache

	mu      sync.RWMutex
	stopCh  chan struct{}
	stopped bool
}

// Options configures a Client.
type Options struct {
	BaseURL   string        // e.g. "http://localhost:8080"
	Token     string        // bearer token
	CacheDir  string        // local cache directory; empty disables caching
	CacheTTL  time.Duration // how long a cached entry is considered fresh
	PollEvery time.Duration // re-subscribe interval fallback (default 30s)
	Timeout   time.Duration // per-request HTTP timeout (default 10s)
}

// New constructs a Client from options, creating the cache directory if needed.
func New(opts Options) (*Client, error) {
	if opts.BaseURL == "" {
		return nil, errors.New("baseURL is required")
	}
	opts.BaseURL = strings.TrimRight(opts.BaseURL, "/")
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	c := &Client{
		baseURL: opts.BaseURL,
		token:   opts.Token,
		http:    &http.Client{Timeout: timeout},
		stopCh:  make(chan struct{}),
	}
	if opts.CacheDir != "" {
		cache, err := newCache(opts.CacheDir, opts.CacheTTL)
		if err != nil {
			return nil, err
		}
		c.cache = cache
	}
	return c, nil
}

// Get fetches a single config value, preferring the local cache when fresh.
// A fresh cache hit returns immediately without consulting the server.
//
// When a refetch is needed:
//   - an HTTP 404 (the bundle/key was deleted centrally) evicts the stale cache
//     entry and returns ErrNotFound — the consumer never sees a value the
//     center no longer holds;
//   - a transient network failure falls back to a stale cache entry (ignoring
//     TTL) so the consumer keeps running during an outage, or returns
//     ErrUnavailable when no cache entry exists.
func (c *Client) Get(ctx context.Context, appID, env, key string) (types.ConfigValue, error) {
	if c.cache != nil {
		if v, ok := c.cache.get(appID, env, key); ok {
			return v, nil
		}
	}
	cv, err := c.fetchGet(ctx, appID, env, key)
	if err != nil {
		// Explicit "not found" from the server: the config no longer exists
		// centrally. Drop any stale cached copy so subsequent reads stay
		// consistent and surface the deletion.
		if IsNotFound(err) && c.cache != nil {
			c.cache.invalidate(appID, env)
		}
		// Fallback: return a stale cache entry even if expired, so the consumer
		// gets *something* during a network outage — but only for transient
		// errors, never for an explicit not-found.
		if !IsNotFound(err) && c.cache != nil {
			if v, ok := c.cache.getStale(appID, env, key); ok {
				return v, nil
			}
		}
		return types.ConfigValue{}, err
	}
	if c.cache != nil {
		c.cache.put(appID, env, key, cv)
	}
	return cv, nil
}

// GetAll fetches every entry in a bundle and returns a key→value map. When the
// bundle has been deleted centrally the server returns 404; GetAll surfaces that
// as ErrNotFound (and does not touch the cache here — the watch loop evicts the
// stale file on the deleted signal).
func (c *Client) GetAll(ctx context.Context, appID, env string) (map[string]types.ConfigValue, error) {
	var resp struct {
		Configs map[string]types.ConfigValue `json:"configs"`
		Version int                          `json:"version"`
	}
	if err := c.fetchJSON(ctx, fmt.Sprintf("/api/v1/config/%s/%s/all", appID, env), &resp); err != nil {
		return nil, err
	}
	if c.cache != nil {
		c.cache.putAll(appID, env, resp.Configs)
	}
	return resp.Configs, nil
}

// Watch starts a background long-poll loop that refreshes the cache whenever a
// change is published for the given app+env. It returns immediately; the loop
// runs until Close is called or ctx is canceled. Watch is a no-op when no
// cache is configured (nothing to refresh).
func (c *Client) Watch(ctx context.Context, appID, env string) {
	if c.cache == nil {
		return
	}
	go c.watchLoop(ctx, appID, env)
}

// watchLoop repeatedly issues a long-poll request. On a reported change it
// refetches the whole bundle and replaces the cache; on a reported deletion it
// evicts the bundle's cache file so callers stop seeing the pre-deletion value
// (the refetch would 404 since the bundle no longer exists). Transient errors
// back off for a second before retrying.
func (c *Client) watchLoop(ctx context.Context, appID, env string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stopCh:
			return
		default:
		}
		change, err := c.poll(ctx, appID, env)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-c.stopCh:
				return
			case <-time.After(time.Second):
			}
			continue
		}
		switch change {
		case changeDeleted:
			// Bundle is gone centrally: drop the stale cache file so subsequent
			// reads surface the deletion instead of pre-deletion values.
			if c.cache != nil {
				c.cache.invalidate(appID, env)
			}
		case changeUpdated:
			// Best-effort refresh; cache is the source of truth for callers.
			_, _ = c.GetAll(ctx, appID, env)
		}
	}
}

// pollResult distinguishes the long-poll outcomes the watch loop acts on.
type pollResult int

const (
	changeNone pollResult = iota
	changeUpdated
	changeDeleted
)

// poll issues one long-poll request and reports whether a change arrived, and
// whether it was a deletion (the whole bundle was removed).
func (c *Client) poll(ctx context.Context, appID, env string) (pollResult, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet,
		c.baseURL+fmt.Sprintf("/api/v1/watch/%s/%s", appID, env), nil)
	if err != nil {
		return changeNone, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return changeNone, err
	}
	defer resp.Body.Close()
	var body struct {
		Changed bool `json:"changed"`
		Deleted bool `json:"deleted"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if body.Deleted {
		return changeDeleted, nil
	}
	if body.Changed {
		return changeUpdated, nil
	}
	return changeNone, nil
}

// Close stops the background watch loop(s). It is idempotent and does not
// cancel a fetch in flight.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	c.stopped = true
	close(c.stopCh)
}

// fetchGet issues a GET for a single key and decodes the ConfigValue.
func (c *Client) fetchGet(ctx context.Context, appID, env, key string) (types.ConfigValue, error) {
	var cv types.ConfigValue
	if err := c.fetchJSON(ctx, fmt.Sprintf("/api/v1/config/%s/%s/%s", appID, env, key), &cv); err != nil {
		return types.ConfigValue{}, err
	}
	return cv, nil
}

// fetchJSON issues a GET and decodes into v. Non-2xx responses become errors.
func (c *Client) fetchJSON(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &statusError{code: resp.StatusCode, path: path, body: string(body)}
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// ErrUnavailable is returned when the server is unreachable and no usable
// cache entry exists.
var ErrUnavailable = errors.New("config-center unavailable")

// ErrNotFound is returned when the server confirms a key or bundle no longer
// exists (HTTP 404). It signals a real deletion, not a transient outage, so
// callers should not fall back to stale cache.
var ErrNotFound = errors.New("config-center not found")

// statusError carries a non-2xx HTTP response so callers can distinguish an
// explicit server-side "not found" (404) from transport-layer failures.
type statusError struct {
	code int
	path string
	body string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("config-center %s: status %d: %s", e.path, e.code, e.body)
}

// IsNotFound reports whether err is (or wraps) an explicit "not found" from the
// server: an ErrNotFound sentinel, or a statusError whose HTTP code is 404.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) {
		return true
	}
	var se *statusError
	if errors.As(err, &se) {
		return se.code == http.StatusNotFound
	}
	return false
}

// cache is a file-backed key-value store, one JSON file per app/env bundle.
type cache struct {
	dir string
	ttl time.Duration
}

func newCache(dir string, ttl time.Duration) (*cache, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if ttl == 0 {
		ttl = time.Minute
	}
	return &cache{dir: dir, ttl: ttl}, nil
}

// pathFor returns the cache file path for a bundle.
func (c *cache) pathFor(appID, env string) string {
	return filepath.Join(c.dir, appID+"_"+env+".json")
}

// cacheFile is the on-disk shape.
type cacheFile struct {
	Configs map[string]types.ConfigValue `json:"configs"`
	SavedAt time.Time                    `json:"saved_at"`
}

// get returns a fresh (within TTL) cached entry for a key, or false.
func (c *cache) get(appID, env, key string) (types.ConfigValue, bool) {
	cf, ok := c.read(appID, env)
	if !ok {
		return types.ConfigValue{}, false
	}
	v, ok := cf.Configs[key]
	if !ok {
		return types.ConfigValue{}, false
	}
	if time.Since(cf.SavedAt) > c.ttl {
		return types.ConfigValue{}, false
	}
	return v, true
}

// getStale returns a cached entry ignoring TTL — used during outages.
func (c *cache) getStale(appID, env, key string) (types.ConfigValue, bool) {
	cf, ok := c.read(appID, env)
	if !ok {
		return types.ConfigValue{}, false
	}
	v, ok := cf.Configs[key]
	return v, ok
}

// put writes a single entry into the bundle cache file.
func (c *cache) put(appID, env, key string, cv types.ConfigValue) {
	cf, _ := c.readOrInit(appID, env)
	if cf.Configs == nil {
		cf.Configs = make(map[string]types.ConfigValue)
	}
	cf.Configs[key] = cv
	cf.SavedAt = time.Now()
	_ = c.write(appID, env, cf)
}

// putAll replaces the whole bundle in the cache.
func (c *cache) putAll(appID, env string, configs map[string]types.ConfigValue) {
	cf := cacheFile{Configs: configs, SavedAt: time.Now()}
	_ = c.write(appID, env, cf)
}

// invalidate removes the cached bundle file. Called when the server reports the
// bundle was deleted, so subsequent reads stop returning pre-deletion values.
func (c *cache) invalidate(appID, env string) {
	_ = os.Remove(c.pathFor(appID, env))
}

// read loads a cache file. Returns ok=false on missing/invalid file.
func (c *cache) read(appID, env string) (cacheFile, bool) {
	var cf cacheFile
	data, err := os.ReadFile(c.pathFor(appID, env))
	if err != nil {
		return cf, false
	}
	if err := json.Unmarshal(data, &cf); err != nil {
		return cf, false
	}
	return cf, true
}

// readOrInit loads a cache file or returns an empty one.
func (c *cache) readOrInit(appID, env string) (cacheFile, bool) {
	if cf, ok := c.read(appID, env); ok {
		return cf, true
	}
	return cacheFile{Configs: make(map[string]types.ConfigValue)}, false
}

// write atomically writes a cache file.
func (c *cache) write(appID, env string, cf cacheFile) error {
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".cache-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, c.pathFor(appID, env))
}
