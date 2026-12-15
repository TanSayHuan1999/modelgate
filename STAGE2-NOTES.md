# Stage 2 notes — streaming, cache, admin UI, repo polish

Built 2026-12-15 on top of stage 1 (`af937e6`).

## What landed

- **Streaming** (`internal/gateway/stream.go`, `internal/httpapi/stream.go`):
  `stream=true` for both providers, emitted as OpenAI-shaped SSE
  chunks (role chunk → delta chunks → finish chunk → optional usage
  chunk when the client sends `stream_options.include_usage` →
  `[DONE]`). Fallback semantics: a retryable failure **before the
  first delta** fails over transparently; a failure mid-stream is
  final (bytes can't be unsent) and is delivered as an SSE error
  object, with the ledger written as an error. The ledger is written
  at stream end with the provider's final usage; when a provider
  omits usage, tokens are estimated (chars/4) and the row is flagged
  `usage_estimated` — surfaced in the log UI as an "est. usage"
  badge.
- **Exact-match cache**: per-route opt-in (`routes.cache_enabled`).
  Key = SHA-256 of route + messages JSON (exactly the spec'd
  material; temperature/max_tokens deliberately excluded). Hits skip
  the upstream entirely, are logged with `cache_hit=true` and zero
  estimated cost, and stream correctly when the original request
  streams. Backed by the `response_cache` table (migration 002,
  shipped with stage 1) / the memory store.
- **Admin UI** (`internal/httpapi/ui.go`), server-rendered in the
  house style (dark slate + teal, no JS framework):
  - Login by `ADMIN_TOKEN` → in-memory session cookie (24h; a
    restart logs everyone out — acceptable for a single-operator
    admin, noted in code).
  - Dashboard: requests / tokens / est. spend / errors + error
    rate / cache hits today; spend by route and by provider.
    Spend is labelled an estimate, with the reason, on the page.
  - Keys: create (plaintext shown **once** on the create response,
    never again — the list page shows no key material), revoke.
  - Routes: list + add/edit form (provider, model, fallback,
    cache toggle).
  - Request log: latest 100 with fallback / cache-hit / est.-usage
    badges and per-row error text.
- **Repo polish**: README (live-demo + video + USAGE slots marked
  as stage 3/4), Dockerfile, docker-compose.yml (app + Postgres),
  GitHub Actions CI (vet + tests with a Postgres service running
  the store integration test), repo topics.

## Tests

`go test ./...` — all pass; `go vet ./...` clean. New in stage 2:

- gateway: streamed content assembly + provider usage; transparent
  fallback when the primary dies before the first delta; estimated
  usage flagged end-to-end when the provider omits it; cache —
  second identical request is a hit (provider called once), a
  different message misses, the hit's ledger row has cost 0, and a
  streamed request is served from cache.
- httpapi: SSE end-to-end (chunk shape, role chunk, `[DONE]`, usage
  chunk only with `include_usage`); UI — unauthenticated redirect,
  wrong-token error, session login, dashboard/routes/logs render,
  UI key creation shows the key once and the list page never does.

## Smoke (local, same rig as stage 1)

- **Real Gemini streaming** via route `fast`: role chunk, content
  deltas ("1," / " 2, 3, 4, 5"), finish + usage chunks.
- **Cache**: a `cachedfast` route (cache on) called twice — second
  response identical, ledger row `cache_hit=true`, cost 0.
- **Streaming forced fallback**: Gemini base pointed at the failing
  stub — the client received the stub's streamed chunks without an
  error, and the ledger row shows `provider=openai-compat,
  fallback_used=true`.

## CI workflow — pending activation

`.github/workflows/ci.yml` could not be pushed: the gh OAuth token
lacks the `workflow` scope (same known limitation as the earlier
projects). The workflow is saved as **`ci.yml.pending`** in the repo
root with activation instructions in its header — move it into
`.github/workflows/` and push with a workflow-scoped token or via
the web UI. Until then the repo has no active CI; the test suite is
green locally (vet + unit + Postgres integration).
