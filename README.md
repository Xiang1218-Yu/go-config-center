# config-center

A lightweight, dependency-light configuration center for small microservice setups — no Etcd or Consul required. Services read config over HTTP, subscribe to changes via long polling, and roll back to history when needed. State lives in memory and snapshots to disk periodically.

## What it does

- **Config storage** keyed by `AppID + Env + Version`; every publish snapshots an immutable version
- **Read API**: single key, batch (`?keys=`), full bundle, with optional `?version=` and `?format=yaml`
- **Write API**: upsert, delete-key, delete-bundle, publish, rollback, rules
- **Change push** via long polling (`GET /api/v1/watch/{appId}/{env}`)
- **Auth**: bearer tokens with per-app/env scope; admin tokens; activate/deactivate/revoke
- **Validation**: regex / enum / numeric-range rules that block publish on failure
- **Persistence**: atomic JSON snapshot every 30s + on graceful shutdown
- **Observability**: health, metrics (QPS, memory, counts), access audit log
- **Go SDK**: local file cache + background watch with outage fallback

## Tech stack

| Layer | Choice |
|-------|--------|
| HTTP | `net/http` (standard library), 1.22+ pattern routing |
| Serialization | `encoding/json` + `gopkg.in/yaml.v3` |
| Persistence | local JSON file, atomic writes |
| Logging | `log` (standard library) |

> **Note on routing:** `system.md` listed `httprouter`, but its radix tree forbids static siblings of a `:param` at the same level — it panics registering `/.../all`, `/.../history`, `/.../versions` alongside `/.../{key}`. Go's 1.22+ `ServeMux` resolves this correctly (static wins over param), so the standard library mux is used instead. The behavior the spec requires is preserved.

## Layout

```
go-config-center/
├── main.go                  # flags → config → server.Start
├── config/config.go         # server config (env + flags)
├── pkg/types/types.go       # shared domain types
├── internal/
│   ├── storage/             # Store interface, in-memory impl, disk snapshot
│   ├── manager/             # config lifecycle (upsert/publish/rollback/validate)
│   ├── notify/              # pub/sub hub + long-poll handler
│   ├── auth/                # tokens + scope + access audit
│   ├── api/                 # handlers, middleware, router, yaml format
│   ├── client/sdk.go        # Go client SDK (cache + watch)
│   ├── server/server.go     # composition root + HTTP lifecycle
│   └── utils/               # id, time, file helpers
├── cmd/demo/main.go         # runnable client example
└── data/                    # snapshot directory (created at runtime)
```

## Build & run

```bash
go build -o config-center .

# first boot mints an admin token (or set CC_DEFAULT_TOKEN to choose it)
./config-center --port 8080 --data ./data

# disable auth for local dev
./config-center --port 8080 --data ./data --no-auth
```

Environment overrides (`config/config.go`): `CC_PORT`, `CC_DATA_DIR`, `CC_DEFAULT_TOKEN`, `CC_PERSIST_INTERVAL`, `CC_ENABLE_AUTH`, `CC_READ_TIMEOUT`, `CC_WRITE_TIMEOUT`, `CC_LONGPOLL_TIMEOUT`.

## API

All protected routes require `Authorization: Bearer <token>`. Admin-only routes require an admin token.

| Method | Path | Scope | Notes |
|--------|------|-------|-------|
| GET | `/api/v1/health` | public | |
| GET | `/api/v1/metrics` | admin | counts, QPS, memory, uptime |
| GET | `/api/v1/audit?n=` | admin | recent access events |
| POST | `/api/v1/admin/save` | admin | flush disk snapshot now |
| GET | `/api/v1/config/{appId}/{env}/{key}` | app/env | `?version=` `?format=yaml` |
| GET | `/api/v1/config/{appId}/{env}` | app/env | `?keys=k1,k2` batch or full |
| GET | `/api/v1/config/{appId}/{env}/all` | app/env | full bundle |
| GET | `/api/v1/config/{appId}/{env}/history` | app/env | change trail |
| GET | `/api/v1/config/{appId}/{env}/versions` | app/env | published versions |
| GET | `/api/v1/config/{appId}/{env}/rules` | app/env | validation rules |
| POST | `/api/v1/config` | body-scoped | add/update one key |
| DELETE | `/api/v1/config/{appId}/{env}/{key}` | app/env | remove one key |
| DELETE | `/api/v1/config/{appId}/{env}` | app/env | remove whole bundle |
| POST | `/api/v1/config/{appId}/{env}/publish` | app/env | snapshot new version |
| POST | `/api/v1/config/{appId}/{env}/rollback` | app/env | body `{"version":N}` |
| PUT | `/api/v1/config/{appId}/{env}/rules` | app/env | set validation rules |
| GET | `/api/v1/watch/{appId}/{env}` | app/env | long-poll; `?since=<unix-nanos>` |
| GET/POST/DELETE | `/api/v1/tokens[...]` | admin | create/list/revoke/activate/deactivate |

## Quick start

```bash
# 1. start
CC_PORT=8080 CC_DEFAULT_TOKEN=admin123 ./config-center &

# 2. set + publish
T=admin123
curl -X POST localhost:8080/api/v1/config -H "Authorization: Bearer $T" \
  -d '{"app_id":"myapp","env":"dev","key":"db_host","value":"localhost","format":"properties"}'
curl -X POST localhost:8080/api/v1/config/myapp/dev/publish -H "Authorization: Bearer $T"

# 3. read
curl localhost:8080/api/v1/config/myapp/dev/db_host -H "Authorization: Bearer $T"

# 4. mint a scoped token
curl -X POST localhost:8080/api/v1/tokens -H "Authorization: Bearer $T" \
  -d '{"app_id":"myapp","description":"myapp only"}'
```

## Client SDK

```go
c, _ := client.New(client.Options{
    BaseURL: "http://localhost:8080",
    Token:   "<token>",
    CacheDir: "/var/cache/cc",
})
defer c.Close()
go c.Watch(ctx, "myapp", "dev") // refresh cache on change

v, err := c.Get(ctx, "myapp", "dev", "db_host") // falls back to cache on outage
```

Run the bundled example: `go run ./cmd/demo -server http://localhost:8080 -token <token>`.

## Design notes

- **Single responsibility**: the store is a dumb key-value holder; the manager owns all mutation invariants and is the only layer that bumps versions or records history; the API layer is thin (decode → call manager → encode); auth is split into credentials/scope (token.go) and the access trail (audit.go).
- **Immutability**: `Publish` snapshots the live bundle into a versioned record; `Rollback` restores from a snapshot as a *new* version, so history is append-only and never loses a published state.
- **Persistence**: in-memory store is the system of record; the disk layer only snapshots and restores — it does not intercept reads/writes — so a snapshot is always eventually consistent rather than transactional with each write.
- **Scope**: a token's `AppID`/`Env`/`Apps` fields narrow which bundles it may touch; `Admin` bypasses. The POST `/config` route scopes on the *body* (checked in-handler) since app/env aren't in the path.

## Extension directions (not implemented)

Encrypted values, env inheritance (`prod` inherits `dev`), Kubernetes ConfigMap sync, canary release by percentage/IP allowlist, and bulk import/export — the surfaces are versioned bundles + rules, so these slot in above the manager without touching storage.
