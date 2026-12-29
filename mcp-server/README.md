# mozia-api MCP Server (`mcp-server/`)

Standalone Go module (`github.com/QuantumNous/new-api/mcp-server`, binary `/mozia-api-mcp`) exposing 49 curated Model Context Protocol (MCP) tools and 4 static resources for safely operating `mozia-api` through its Personal Access Token (PAT) admin APIs.

## Design Highlights

- **Per-caller PAT pass-through (zero stored credentials in HTTP mode)**: Every HTTP call carries `Authorization: Bearer <nap_...>`. Permissions and audit logs (`token_ref`) are enforced directly by `mozia-api`.
- **Two-step confirmation + optimistic lock**: All L2 write tools require preview without `confirm_token`, returning a structured Diff, warnings, `requires_human_approval` flag, and a 5-minute HMAC-SHA256 `confirm_token` bound to `{tool, args_sha, state_sha, caller_ref}`. Re-running checks `state_sha` against live upstream state before applying.
- **High-risk guardrails**: Refuses deleting live (`status=1`) channels; flags `requires_human_approval=true` for deletions, wallet decreases or `|delta_usd| > 100`, permanent task-limit pauses, extreme discount swings (`< 0.05`, `> 2.0`, or `> 50%`), and large batches.
- **Secret redaction & untrusted-output isolation**: Channel keys are Write-Only (SHA-256 prefix fingerprint only); proxy/header secrets are redacted; external log/error strings are isolated in `untrusted_*` fields.
- **Dual-ledger wallet accuracy**: `PUT /api/user/` does not modify balance in `mozia-api`. Use `mozia_wallet_adjust` (`paid` / `gift`) for USD balance adjustments and `user_group_update` for minimal-scope (`user_management:group_write`) group changes.

## Toolsets (49 tools)

| Toolset | Count | Purpose |
| --- | ---: | --- |
| `ops` | 3 | Server status/readiness, end-to-end model diagnosis, cluster/node-sync/perf health |
| `logs_report` | 6 | Log search/stat/aggregation, usage analytics, drift-free audit search, Mozia dual-ledger consumption report |
| `pricing_mozia` | 11 | Price books, bindings/overrides, effective price preview, batch item upsert/delete, base model pricing (auto-version), official baseline pricing, channel cost rules |
| `channel` | 12 | Channel list/get/test/status/fetch-models/fix/create/copy/update/reorder/delete(disabled-only), legacy task-plugin migration |
| `catalog_group` | 6 | Vendor upsert, model metadata batch upsert, synchronized 4-option group config, safe option patch, vendor compliance filings |
| `wallet_policy` | 4 | Dual-ledger wallet inspect & adjust (`paid`/`gift`), model quota-source policy list & manage |
| `task_limit` | 4 | Worker queue snapshots/overrides/catalog, per-user task usage, sync-cluster detection, override set/delete |
| `user_token` | 3 | User search, safe create/profile update, minimal-scope user/token group update (`expected_group`) |

## Quickstart

### Stdio (local agent)

```bash
cd mcp-server
NEWAPI_BASE_URL=http://127.0.0.1:3369 \
NEWAPI_PAT=replace_with_personal_access_token \
MCP_TRANSPORT=stdio \
MCP_ALLOW=read \
GOWORK=off go run ./cmd/mozia-api-mcp
```

### Streamable HTTP (Docker Compose sidecar)

`docker-compose.mozia.yml` runs `mozia-api-mcp` from the same image as `mozia-api` on `127.0.0.1:8085`, attached only to `mozia-api-network` (never directly to PostgreSQL):

- `POST /mcp` (Streamable HTTP JSON-RPC, requires `Authorization: Bearer <pat>`)
- `GET /healthz` (process liveness)
- `GET /readyz` (upstream `http://mozia-api:3000/readyz` check)
- `GET /metrics` (Prometheus metrics `mozia_api_mcp_*`)

## Environment Variables

| Variable | Default | Description |
| --- | --- | --- |
| `NEWAPI_BASE_URL` | *(required)* | Direct internal `mozia-api` origin (e.g. `http://mozia-api:3000`) |
| `MCP_TRANSPORT` | `http` | `http` or `stdio` |
| `NEWAPI_PAT` | *(stdio only)* | Required for `stdio`; forbidden in `http` mode |
| `MCP_LISTEN` | `:8085` | HTTP listen address |
| `MCP_ALLOW` | `read` | Maximum exposed tier: `read`, `operate`, or `write` |
| `MCP_TOOLSETS` | *(all 8)* | Comma-separated subset of toolsets |
| `MCP_CONFIRM_SECRET` | *(ephemeral)* | HMAC key for `confirm_token` (>= 32 bytes recommended in production) |
| `MCP_CONFIRM_TTL` | `5m` | Confirmation token lifetime |
| `MCP_UPSTREAM_RPS` | `1.5` | Token-bucket rate limit against `mozia-api` |
| `MCP_UPSTREAM_BURST` | `10` | Rate-limit burst size |
| `MCP_UPSTREAM_TIMEOUT` | `30s` | Default upstream HTTP timeout |
| `MCP_CACHE_TTL` | `20s` | Caller-isolated read cache TTL (`0` disables) |
| `MCP_QUOTA_PER_UNIT` | `500000` | Quota units per `$1.00 USD` |
| `MCP_MAX_BATCH_ITEMS` | `120` | Max expanded items in batch price-book operations |
| `MCP_MAX_QUOTA_DELTA_USD` | `1000` | Hard per-call USD cap for wallet adjustments |
| `MCP_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error` |
| `TZ` | local | Timezone for formatted timestamp strings |

## Verification

```bash
cd mcp-server
GOWORK=off go vet ./...
GOWORK=off go build ./...
GOWORK=off go run ./tools/contractcheck -repo ..
GOWORK=off go test -race -count=1 ./...
GOWORK=off go run ./cmd/mozia-api-mcp manifest
```
