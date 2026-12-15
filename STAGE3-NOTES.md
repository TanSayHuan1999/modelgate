# Stage 3 notes — deploy (2026-12-15)

- Deployed as a tenant on vps-1 at 127.0.0.1:8086 via DEPLOY.md
  (no rebuild). Commit f96461c added docker-compose.server.yml,
  the env_file secret route, and the runbook.
- The Gemini key was copied ON THE SERVER from /srv/doclens/env
  into /srv/modelgate/env; it was never printed or transferred.
  ADMIN_TOKEN generated on the server.
- Public demo key created via the admin API: name "public-demo",
  10 req/min, 200k tokens/month budget. It is published in
  docs/USAGE.md on purpose (budget-capped and revocable).
- DNS: modelgate.eveningstack.com A record added by Say Huan
  (Porkbun, TTL 600). Caddy obtained the Let's Encrypt certificate
  after one reload (it had been in ACME backoff from pre-DNS
  attempts).
- Verified live from the public internet, 2026-12-15:
  GET /healthz -> {"ok":true}; POST /v1/chat/completions with the
  demo key (route "fast") -> "gateway ok" with provider usage;
  a bad key -> 401 with an OpenAI-shaped error body.
- The seeded routes on the server are the code defaults
  (fast / smart / cachedfast on the gemini-3.5 models).
- CI activated 2026-12-15 via the GitHub web UI (commit 6173185);
  run #1 passed in 47s. ci.yml.pending removed afterwards.
