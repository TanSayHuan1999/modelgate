-- Exact-match response cache (stage 2). One row per (route, request hash);
-- the stored response is the normalised gateway result, re-rendered on hit.

CREATE TABLE IF NOT EXISTS response_cache (
    id                BIGSERIAL PRIMARY KEY,
    route             TEXT NOT NULL,
    cache_key         TEXT NOT NULL,
    provider          TEXT NOT NULL DEFAULT '',
    model             TEXT NOT NULL DEFAULT '',
    response_json     JSONB NOT NULL,
    prompt_tokens     INT NOT NULL DEFAULT 0,
    completion_tokens INT NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (route, cache_key)
);
