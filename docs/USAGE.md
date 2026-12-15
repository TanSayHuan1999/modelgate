# Using modelgate

modelgate speaks the OpenAI API. If your code already talks to
`api.openai.com`, it talks to modelgate by changing the base URL and
the key — nothing else.

**Live instance:** https://modelgate.eveningstack.com
**Public demo key** (rate-limited to 10 requests/minute, capped at
200k tokens/month, revocable at any time — it is published on purpose
so you can try the API):

```
mg-0ad4e3eb2425d76881f2a87a5c940130e9d6e03cbc3a1547
```

Every example below was run against the live instance.

## Quickstart

```bash
curl https://modelgate.eveningstack.com/v1/chat/completions \
  -H "Authorization: Bearer mg-0ad4e3eb2425d76881f2a87a5c940130e9d6e03cbc3a1547" \
  -H "Content-Type: application/json" \
  -d '{"model":"fast","messages":[{"role":"user","content":"Say exactly: gateway ok"}]}'
```

Response (OpenAI-shaped, verified live):

```json
{"choices":[{"finish_reason":"stop","index":0,
  "message":{"content":"gateway ok","role":"assistant"}}],
 "created":1797311740,"id":"chatcmpl-7271525bc410f91c74987ce3",
 "model":"fast","object":"chat.completion",
 "usage":{"prompt_tokens":6,"completion_tokens":2,"total_tokens":8}}
```

The `model` field names a **route**, not a raw model:

| Route | Provider → model | Fallback |
|---|---|---|
| `fast` | Gemini → gemini-3.5-flash-lite | OpenAI-compatible upstream (when configured) |
| `smart` | Gemini → gemini-3.5-flash | OpenAI-compatible upstream (when configured) |
| `cachedfast` | Gemini → gemini-3.5-flash-lite, exact-match cache on | — |

You can also pass a provider's real model name for a direct
passthrough. Health check: `GET /healthz` → `{"ok":true}`.

Errors are OpenAI-shaped too. A bad key, verified live:

```json
{"error":{"code":null,"message":"invalid or revoked gateway key","type":"authentication_error"}}
```

(HTTP 401. Rate-limit and budget stops return 429 and 402 the same way.)

## Streaming

Send `"stream": true` and you get OpenAI-style SSE chunks
(`chat.completion.chunk` objects, `data: [DONE]` at the end). If the
primary provider dies before the first byte, the gateway still fails
over to the route's fallback; the ledger records `fallback_used`.

## Use it from the OpenAI SDK (Python)

```python
from openai import OpenAI

client = OpenAI(
    base_url="https://modelgate.eveningstack.com/v1",
    api_key="mg-0ad4e3eb2425d76881f2a87a5c940130e9d6e03cbc3a1547",  # demo key
)

resp = client.chat.completions.create(
    model="fast",  # a modelgate route
    messages=[{"role": "user", "content": "Explain an LLM gateway in one line."}],
)
print(resp.choices[0].message.content)
```

Any other OpenAI-compatible client (the JS SDK, LangChain, curl in a
shell script) works the same way: base URL + gateway key.

## Keys, budgets, and the ledger

Gateway keys are managed by the operator in the admin UI (`/admin`,
login with the instance's `ADMIN_TOKEN`) or via the key API:

```bash
curl -X POST https://modelgate.eveningstack.com/admin/api/keys \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"my-app","rate_limit_per_min":60,"monthly_token_budget":1000000}'
```

The plaintext key is returned **once**; only its SHA-256 hash is
stored. Each key carries a token-bucket rate limit and a monthly
token budget that hard-stops at the cap.

Every request lands in the ledger — key, route, provider, model,
tokens in/out, latency, status, cache hit, fallback flag, and an
estimated cost. Costs come from a per-model price table in the repo
and are labelled estimates; models without a verified price entry
(the gemini-3.5 pair, currently) log cost 0 = "unknown" rather than
an invented number. The admin dashboard aggregates spend by route,
provider, and key.

## Run your own

Docker Compose is the short path (see the repo README for the full
notes):

```bash
cp env.example env   # fill in GEMINI_API_KEY and ADMIN_TOKEN
printf 'DB_PASSWORD=%s\n' "$(openssl rand -hex 24)" > .env
docker compose up -d --build
curl localhost:8087/healthz
```

To add an OpenAI-compatible upstream (OpenAI itself, a local
inference server, another gateway), set `OPENAI_COMPAT_BASE_URL` and
`OPENAI_COMPAT_API_KEY` in the app environment and point a route's
fallback — or primary — at it.
