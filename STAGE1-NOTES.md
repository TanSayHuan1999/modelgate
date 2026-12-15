# Stage 1 notes — core gateway

Built 2026-12-15. Non-streaming core: config, schema, two providers,
the chat endpoint with auth / rate limit / budget / fallback, the
ledger, and the admin key-management API.

## What landed

- **Config** (`internal/config`): env only — `DATABASE_URL` (empty =
  in-memory store with a loud warning), `PORT` (default 8087),
  `GEMINI_API_KEY`, `GEMINI_BASE_URL`, `OPENAI_COMPAT_BASE_URL`,
  `OPENAI_COMPAT_API_KEY`, `ADMIN_TOKEN`.
- **Schema** (`migrations/001_init.sql`, idempotent, applied at boot):
  `api_keys` (hash only — plaintext shown once at creation),
  `routes`, `request_log`. Two columns beyond the plan's list, both
  load-bearing for stage 2's UI: `fallback_used` (badge) and
  `usage_estimated` (flags estimated stream usage instead of passing
  it off as exact). `002_cache.sql` (response_cache table) also
  landed; the cache *behaviour* is stage 2.
- **Providers** (`internal/provider`):
  - `gemini` — native generateContent adapter. OpenAI↔Gemini
    translation is pure functions with golden-fixture tests; system
    messages fold into `systemInstruction`, assistant turns become
    `model` turns, usage comes from `usageMetadata`, finish reasons
    are mapped to the OpenAI vocabulary.
  - `openai-compat` — passthrough adapter for any OpenAI-shaped
    upstream (configurable base URL).
  - Price table with the two 2.5-generation models, commented as
    **estimates to verify at deploy time**.
- **Gateway** (`internal/gateway`): Bearer-key auth (SHA-256 hash
  lookup, revoked keys rejected) → route resolution (the request's
  `model` names a route; unknown names pass through directly —
  `gemini-*` to Gemini, anything else to the compat upstream) →
  per-key token-bucket rate limit (429 + `Retry-After`) → monthly
  budget check over the ledger (402 `insufficient_quota`) → provider
  call → **fallback once on retryable errors only** (5xx / 429 /
  transport; a 400 does not fail over) → ledger write with tokens,
  latency, status and estimated cost.
- **HTTP** (`internal/httpapi`): `POST /v1/chat/completions`
  (OpenAI-shaped in/out, content parts flattened to text),
  `GET /healthz`, key-management API under `/admin/api/keys`
  (Bearer `ADMIN_TOKEN`): create (returns the key once), list
  (no key material), revoke. `stream=true` is rejected with a clear
  400 until stage 2.
- **Stub upstream** (`cmd/stubupstream`): a clearly-labelled test
  double (`STUB UPSTREAM RESPONSE (test double — not a real model)`),
  with a `-fail` mode that 500s everything for fallback tests.

## Deviation from the plan — seed model names

The plan named `gemini-2.5-flash-lite` / `gemini-2.5-flash` as the
seed models. Probed live on 2026-12-15: this Gemini account gets
**404 "no longer available to new users"** for both (and for
gemini-2.0-flash); the error itself points at the 3.5 generation.
`gemini-3.5-flash-lite` and `gemini-3.5-flash` answer normally, so
the seeds use those, keeping the plan's shape (fast = lite tier with
compat fallback, smart = flash tier). The price table deliberately
has **no 3.5 entries** — their prices are unverified, so the ledger
shows cost 0 ("unknown") for them rather than an invented number,
until the deploy-time price check.

## Tests

`go test ./...` — all pass; `go vet ./...` clean.

- provider: golden fixtures for Gemini request/response translation,
  finish-reason mapping, full adapter path against a fake server,
  500 → retryable classification.
- gateway (stub providers + memory store): route-name routing,
  direct passthrough both ways, fallback on stub 500 (ledger shows
  `fallback_used`), no fallback on 400, token-bucket rate limit
  (3rd request at 2/min rejected with Retry-After), budget hard stop
  (2nd request after 15/10 tokens used), ledger field-by-field,
  auth incl. revoked keys.
- httpapi: end-to-end — 401 without a key, admin creates a key,
  chat returns the OpenAI shape with usage, revoke → 401.
- store: Postgres integration test (env-gated) — migrations, key
  CRUD, seeded routes, ledger month-sum, cache round-trip, dashboard.

## Smoke (local, throwaway PG 16 on :54399)

- **Real Gemini through the gateway**: route `fast` →
  `gemini-3.5-flash-lite` answered "gateway ok" with provider usage
  (7 prompt / 2 completion tokens) in the OpenAI-shaped response.
  Run via `~/workspace/modelgate-local/run_with_gemini.py`, the
  surrogate-key launcher pattern from doclens.
- **Direct passthrough**: a non-route, non-Gemini model name was
  served by the local stub upstream.
- **Forced fallback**: with `GEMINI_BASE_URL` pointed at the stub in
  `-fail` mode, route `fast` failed over to the compat stub; the
  ledger row records `provider=openai-compat, fallback_used=true`,
  status ok, stub usage 11/7.
