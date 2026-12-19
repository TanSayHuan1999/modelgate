# modelgate

Every AI app talks to AI models differently, costs run away, and when a provider fails the app fails with it.
The plumbing behind AI products, with spending under control.
One shared doorway for all models — if one provider fails, requests switch to a backup automatically, and every access key carries a hard monthly cap (the public demo key: 200,000 tokens a month, then it stops).

**One endpoint for every model.**

modelgate is a self-hosted LLM gateway with an OpenAI-compatible API.
Point any OpenAI client at it — change only the base URL — and it adds
the things a platform team actually needs on top of raw model APIs:

- **Named routes** (`fast`, `smart`, …) that map to a provider + model,
  so swapping models is a config change, not a code change.
- **Automatic fallback**: when a route's primary provider fails with a
  retryable error (5xx, 429, timeout), the request fails over to the
  route's fallback — and the ledger says it happened.
- **Per-key controls**: gateway API keys with a token-bucket rate
  limit and a monthly token budget that hard-stops at the cap.
- **A full request ledger**: every request recorded with key, route,
  provider, model, tokens in/out, latency, status and an estimated
  cost, with a dashboard to read it.
- **An exact-match response cache** (per-route opt-in) for the
  prompts you send over and over.

Providers: Google Gemini (native API, translated) and any
OpenAI-compatible upstream (configurable base URL).

**Live demo:** https://modelgate.eveningstack.com — try it with the public demo key in [docs/USAGE.md](docs/USAGE.md)

## Demo

https://github.com/user-attachments/assets/07a17624-34d6-4dcb-8cb2-0263e5893ab3

## How it works

```
client ──Bearer mg-…──▶ POST /v1/chat/completions
                          │
                          ├─ authenticate key (SHA-256 hash lookup)
                          ├─ resolve route (model field = route name,
                          │    or a direct provider model passthrough)
                          ├─ rate limit (token bucket per key) ── 429 + Retry-After
                          ├─ budget check (this month's tokens) ── 402 at the cap
                          ├─ exact-match cache (if the route opted in)
                          ├─ provider call ── on retryable failure ──▶ fallback
                          └─ ledger write (tokens, latency, est. cost, badges)
```

Two provider adapters translate between the OpenAI wire shape and
each upstream:

- `gemini` — native `generateContent`: system messages fold into
  `systemInstruction`, assistant turns become `model` turns, usage is
  read from `usageMetadata`. Translation is pure functions with
  golden-fixture tests.
- `openai-compat` — rebuilds the request for any OpenAI-shaped
  upstream (OpenAI, OpenRouter, a local model server, …).

Streaming (`stream: true`) works for both providers. If a provider
omits usage on a stream, the gateway estimates tokens (chars/4) and
**flags the ledger row as estimated** — an estimate is never passed
off as an exact count.

## Honesty notes

- **Costs are estimates.** The ledger prices requests from a small
  per-model table in `internal/provider/pricing.go`. It is labelled
  an estimate in the code and everywhere the UI shows a dollar
  figure; it is not billing data. Models with no verified price get
  cost 0 ("unknown"), never an invented number.
- **The fallback demo uses a stub.** `cmd/stubupstream` is a test
  double whose every response says so. It exists to prove failover
  behaviour in tests and demos; it is never presented as a real
  provider.

## API

```bash
curl https://your-host/v1/chat/completions \
  -H "Authorization: Bearer mg-…" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "fast",
    "messages": [{"role": "user", "content": "Hello"}],
    "stream": false
  }'
```

- `POST /v1/chat/completions` — OpenAI-compatible, streaming and not.
  `model` is a route name (`fast`, `smart`) or a direct model
  (`gemini-*` goes to Gemini; anything else to the compat upstream).
- `GET /healthz` — `{"ok": true}`.
- Admin UI at `/admin` (login with `ADMIN_TOKEN`): dashboard, key
  management, route editing, request log.
- Key-management API: `POST /admin/api/keys` (returns the plaintext
  key **once** — only its hash is stored), `GET /admin/api/keys`,
  `POST /admin/api/keys/{id}/revoke`. Bearer `ADMIN_TOKEN`.

Seeded routes: `fast` = Gemini `gemini-3.5-flash-lite` with the same
model over the compat upstream as fallback; `smart` = Gemini
`gemini-3.5-flash`. (The 2.5-generation models return 404 for new
Gemini accounts; see STAGE1-NOTES.md.)

## Run it

With Docker:

```bash
docker compose up --build
# app on http://localhost:8087, Postgres alongside
```

Set at least `GEMINI_API_KEY` and `ADMIN_TOKEN` (see
`docker-compose.yml`). Or natively:

```bash
DATABASE_URL=postgres://… PORT=8087 \
GEMINI_API_KEY=… ADMIN_TOKEN=… \
OPENAI_COMPAT_BASE_URL=https://api.openai.com/v1 OPENAI_COMPAT_API_KEY=… \
go run ./cmd/modelgate
```

Without `DATABASE_URL` it runs on an in-memory store (keys and the
ledger don't survive a restart) — fine for a look around, loudly
warned about in the log.

Create your first key:

```bash
curl -X POST localhost:8087/admin/api/keys \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"name":"my-app","rate_limit_per_min":60,"monthly_token_budget":1000000}'
```

## Docs

- `docs/USAGE.md` — quickstart + integration examples,
  verified against the live API.

## Stack

Go (stdlib `net/http`) + pgx + PostgreSQL. Server-rendered admin UI,
no JS framework. MIT licensed.
