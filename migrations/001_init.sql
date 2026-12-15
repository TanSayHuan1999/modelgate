-- modelgate schema (stage 1). Idempotent: applied at every boot.
--
-- fallback_used / usage_estimated are deliberate additions to the base
-- column list: the request-log UI needs to badge fallback serves, and
-- streamed responses whose provider omitted usage get a flagged token
-- estimate instead of silently pretending the numbers are exact.

CREATE TABLE IF NOT EXISTS api_keys (
    id                   BIGSERIAL PRIMARY KEY,
    name                 TEXT NOT NULL,
    key_hash             TEXT NOT NULL UNIQUE,
    rate_limit_per_min   INT NOT NULL DEFAULT 0,   -- 0 = unlimited
    monthly_token_budget BIGINT NOT NULL DEFAULT 0, -- 0 = unlimited
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at           TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS routes (
    name             TEXT PRIMARY KEY,
    provider         TEXT NOT NULL,
    model            TEXT NOT NULL,
    fallback_provider TEXT,
    fallback_model    TEXT,
    cache_enabled    BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS request_log (
    id                BIGSERIAL PRIMARY KEY,
    api_key_id        BIGINT REFERENCES api_keys(id),
    route             TEXT NOT NULL DEFAULT '',
    provider          TEXT NOT NULL DEFAULT '',
    model             TEXT NOT NULL DEFAULT '',
    prompt_tokens     INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0,
    latency_ms        INT NOT NULL DEFAULT 0,
    status            TEXT NOT NULL DEFAULT '',
    error             TEXT NOT NULL DEFAULT '',
    estimated_cost_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
    cache_hit         BOOLEAN NOT NULL DEFAULT false,
    fallback_used     BOOLEAN NOT NULL DEFAULT false,
    usage_estimated   BOOLEAN NOT NULL DEFAULT false,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS request_log_key_month
    ON request_log (api_key_id, created_at);

-- Seed routes. "fast" falls back to the same model over the
-- OpenAI-compatible upstream (whatever OPENAI_COMPAT_BASE_URL points at);
-- in tests that upstream is a stub, always labelled as one.
-- Model names: the Gemini account used for development can only call
-- the 3.5 generation (2.5 models return 404 "no longer available to
-- new users" — probed 2026-12-15, see STAGE1-NOTES.md).
INSERT INTO routes (name, provider, model, fallback_provider, fallback_model, cache_enabled)
VALUES ('fast', 'gemini', 'gemini-3.5-flash-lite', 'openai-compat', 'gemini-3.5-flash-lite', false)
ON CONFLICT (name) DO NOTHING;

INSERT INTO routes (name, provider, model, fallback_provider, fallback_model, cache_enabled)
VALUES ('smart', 'gemini', 'gemini-3.5-flash', NULL, NULL, false)
ON CONFLICT (name) DO NOTHING;
