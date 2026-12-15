# Deploying modelgate on vps-1 — WITHOUT a rebuild

modelgate becomes a tenant on vps-1 (Hetzner CX23, 5.222.0.70) at
https://modelgate.eveningstack.com → 127.0.0.1:8086.

**Do NOT redeploy the cloud-init bootstrap for this.** A rebuild
wipes every tenant's database and deletes `/srv/doclens/env` (the
Gemini key, which exists nowhere else). This runbook adds the tenant
surgically over SSH instead: the other apps, their data, and the
doclens key are untouched throughout.

Everything runs from Say Huan's Mac over SSH (the `deploy` user has
NOPASSWD sudo and docker access).

## Steps reserved for Say Huan

1. **Porkbun**: add A record `modelgate` → `5.222.0.70`, TTL 600
   (same as the existing subdomains). Until DNS resolves, Caddy
   cannot issue the certificate; everything else can be deployed
   first and the site goes live the moment the record propagates.

## Runbook (SSH session from the Mac)

```bash
ssh -i ~/Downloads/vps-deploy-key deploy@5.222.0.70

# 1. Clone the stack (public repo, anonymous clone is fine).
#    /srv is root-owned on this box: create + chown first.
sudo mkdir -p /srv/modelgate
sudo chown deploy:deploy /srv/modelgate
git clone https://github.com/TanSayHuan1999/modelgate.git /srv/modelgate
cd /srv/modelgate

# 2. Secrets: random DB password for compose interpolation (.env),
#    and the app env file. The Gemini key is copied ON THE SERVER
#    from doclens's env file — it never travels or gets printed.
printf 'DB_PASSWORD=%s\n' "$(openssl rand -hex 24)" > .env
chmod 600 .env
sudo grep '^GEMINI_API_KEY=' /srv/doclens/env > env
printf 'ADMIN_TOKEN=%s\n' "$(openssl rand -hex 24)" >> env
chmod 600 env

# 3. Bring the stack up (db + app on 127.0.0.1:8086)
docker compose -f docker-compose.yml -f docker-compose.server.yml up -d --build
curl -s localhost:8086/healthz    # {"ok":true}

# 4. Route the subdomain (Caddy issues the certificate automatically
#    once DNS resolves)
printf '\nmodelgate.eveningstack.com {\n    reverse_proxy 127.0.0.1:8086\n}\n' > /tmp/mg-block.txt
sudo sh -c 'cat /tmp/mg-block.txt >> /etc/caddy/Caddyfile'
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy

# 5. Create the public demo key (budget-capped, revocable — it is
#    published in the README on purpose so anyone can try the API)
ADMIN_TOKEN=$(grep '^ADMIN_TOKEN=' env | cut -d= -f2)
curl -s -X POST localhost:8086/admin/api/keys \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"public-demo","rate_limit_per_min":10,"monthly_token_budget":200000}'

# 6. Verify from the outside (after DNS propagates)
curl -s https://modelgate.eveningstack.com/healthz
curl -s https://modelgate.eveningstack.com/v1/chat/completions \
  -H "Authorization: Bearer <demo key>" -H 'Content-Type: application/json' \
  -d '{"model":"fast","messages":[{"role":"user","content":"Say: gateway ok"}]}'
```

## Rollback

```bash
cd /srv/modelgate
docker compose -f docker-compose.yml -f docker-compose.server.yml down
# remove the modelgate block from /etc/caddy/Caddyfile, then
sudo systemctl reload caddy
```

Removing the tenant touches nothing else on the box.

## Notes

- Updates after deploy: `cd /srv/modelgate && git pull && docker
  compose -f docker-compose.yml -f docker-compose.server.yml up -d
  --build` — the DB volume and both secret files persist.
- The Gemini key is shared with doclens's free-tier quota pool; the
  demo key's monthly budget is the guardrail.
- Costs in the ledger are estimates from the in-repo price table;
  the gemini-3.5 models currently have no verified price entry, so
  their requests log cost 0 (unknown) — see STAGE1-NOTES.md.
