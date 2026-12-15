package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore is the production Store.
type PostgresStore struct {
	Pool *pgxpool.Pool
}

func (s *PostgresStore) CreateKey(ctx context.Context, k *APIKey) error {
	return s.Pool.QueryRow(ctx,
		`INSERT INTO api_keys (name, key_hash, rate_limit_per_min, monthly_token_budget)
		 VALUES ($1,$2,$3,$4) RETURNING id, created_at`,
		k.Name, k.KeyHash, k.RateLimitPerMin, k.MonthlyTokenBudget,
	).Scan(&k.ID, &k.CreatedAt)
}

func (s *PostgresStore) GetKeyByHash(ctx context.Context, hash string) (*APIKey, error) {
	k := &APIKey{}
	err := s.Pool.QueryRow(ctx,
		`SELECT id, name, key_hash, rate_limit_per_min, monthly_token_budget, created_at, revoked_at
		 FROM api_keys WHERE key_hash = $1`, hash,
	).Scan(&k.ID, &k.Name, &k.KeyHash, &k.RateLimitPerMin, &k.MonthlyTokenBudget, &k.CreatedAt, &k.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return k, err
}

func (s *PostgresStore) ListKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, name, key_hash, rate_limit_per_min, monthly_token_budget, created_at, revoked_at
		 FROM api_keys ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		var k APIKey
		if err := rows.Scan(&k.ID, &k.Name, &k.KeyHash, &k.RateLimitPerMin, &k.MonthlyTokenBudget, &k.CreatedAt, &k.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *PostgresStore) RevokeKey(ctx context.Context, id int64) error {
	ct, err := s.Pool.Exec(ctx,
		`UPDATE api_keys SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) GetRoute(ctx context.Context, name string) (*Route, error) {
	r := &Route{}
	var fbP, fbM *string
	err := s.Pool.QueryRow(ctx,
		`SELECT name, provider, model, fallback_provider, fallback_model, cache_enabled
		 FROM routes WHERE name = $1`, name,
	).Scan(&r.Name, &r.Provider, &r.Model, &fbP, &fbM, &r.CacheEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if fbP != nil {
		r.FallbackProvider = *fbP
	}
	if fbM != nil {
		r.FallbackModel = *fbM
	}
	return r, nil
}

func (s *PostgresStore) ListRoutes(ctx context.Context) ([]Route, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT name, provider, model, fallback_provider, fallback_model, cache_enabled
		 FROM routes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Route
	for rows.Next() {
		var r Route
		var fbP, fbM *string
		if err := rows.Scan(&r.Name, &r.Provider, &r.Model, &fbP, &fbM, &r.CacheEnabled); err != nil {
			return nil, err
		}
		if fbP != nil {
			r.FallbackProvider = *fbP
		}
		if fbM != nil {
			r.FallbackModel = *fbM
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertRoute(ctx context.Context, r *Route) error {
	var fbP, fbM any
	if r.FallbackProvider != "" {
		fbP = r.FallbackProvider
	}
	if r.FallbackModel != "" {
		fbM = r.FallbackModel
	}
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO routes (name, provider, model, fallback_provider, fallback_model, cache_enabled)
		 VALUES ($1,$2,$3,$4,$5,$6)
		 ON CONFLICT (name) DO UPDATE SET provider=EXCLUDED.provider, model=EXCLUDED.model,
		   fallback_provider=EXCLUDED.fallback_provider, fallback_model=EXCLUDED.fallback_model,
		   cache_enabled=EXCLUDED.cache_enabled`,
		r.Name, r.Provider, r.Model, fbP, fbM, r.CacheEnabled)
	return err
}

func (s *PostgresStore) WriteLog(ctx context.Context, e *LogEntry) error {
	return s.Pool.QueryRow(ctx,
		`INSERT INTO request_log (api_key_id, route, provider, model, prompt_tokens,
		   completion_tokens, latency_ms, status, error, estimated_cost_usd,
		   cache_hit, fallback_used, usage_estimated)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id, created_at`,
		e.APIKeyID, e.Route, e.Provider, e.Model, e.PromptTokens, e.CompletionTokens,
		e.LatencyMS, e.Status, e.Error, e.EstimatedCostUSD, e.CacheHit, e.FallbackUsed,
		e.UsageEstimated,
	).Scan(&e.ID, &e.CreatedAt)
}

func (s *PostgresStore) MonthTokens(ctx context.Context, apiKeyID int64, since time.Time) (int64, error) {
	var total int64
	err := s.Pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(prompt_tokens + completion_tokens), 0)
		 FROM request_log WHERE api_key_id = $1 AND created_at >= $2`,
		apiKeyID, since).Scan(&total)
	return total, err
}

func (s *PostgresStore) RecentLogs(ctx context.Context, limit int) ([]LogEntry, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, COALESCE(api_key_id,0), route, provider, model, prompt_tokens,
		   completion_tokens, latency_ms, status, error, estimated_cost_usd,
		   cache_hit, fallback_used, usage_estimated, created_at
		 FROM request_log ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		var e LogEntry
		if err := rows.Scan(&e.ID, &e.APIKeyID, &e.Route, &e.Provider, &e.Model,
			&e.PromptTokens, &e.CompletionTokens, &e.LatencyMS, &e.Status, &e.Error,
			&e.EstimatedCostUSD, &e.CacheHit, &e.FallbackUsed, &e.UsageEstimated,
			&e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PostgresStore) Dashboard(ctx context.Context, dayStart time.Time) (*Dashboard, error) {
	d := &Dashboard{}
	err := s.Pool.QueryRow(ctx,
		`SELECT COUNT(*), COALESCE(SUM(prompt_tokens + completion_tokens),0),
		   COALESCE(SUM(estimated_cost_usd),0),
		   COALESCE(SUM(CASE WHEN status='error' THEN 1 ELSE 0 END),0),
		   COALESCE(SUM(CASE WHEN cache_hit THEN 1 ELSE 0 END),0)
		 FROM request_log WHERE created_at >= $1`, dayStart,
	).Scan(&d.RequestsToday, &d.TokensToday, &d.EstSpendToday, &d.ErrorsToday, &d.CacheHitsToday)
	if err != nil {
		return nil, err
	}
	d.SpendByRoute, err = s.spendBy(ctx, "route", dayStart)
	if err != nil {
		return nil, err
	}
	d.SpendByProvider, err = s.spendBy(ctx, "provider", dayStart)
	return d, err
}

func (s *PostgresStore) spendBy(ctx context.Context, col string, dayStart time.Time) ([]SpendRow, error) {
	// col is an internal constant ("route" | "provider"), never user input.
	rows, err := s.Pool.Query(ctx,
		`SELECT `+col+`, COUNT(*), COALESCE(SUM(prompt_tokens + completion_tokens),0),
		   COALESCE(SUM(estimated_cost_usd),0)
		 FROM request_log WHERE created_at >= $1 GROUP BY `+col+` ORDER BY 4 DESC`, dayStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpendRow
	for rows.Next() {
		var r SpendRow
		if err := rows.Scan(&r.Name, &r.Requests, &r.Tokens, &r.EstSpend); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetCache(ctx context.Context, route, cacheKey string) (*CacheEntry, error) {
	e := &CacheEntry{}
	err := s.Pool.QueryRow(ctx,
		`SELECT route, cache_key, provider, model, response_json, prompt_tokens,
		   completion_tokens, created_at
		 FROM response_cache WHERE route = $1 AND cache_key = $2`, route, cacheKey,
	).Scan(&e.Route, &e.CacheKey, &e.Provider, &e.Model, &e.ResponseJSON,
		&e.PromptTokens, &e.CompletionTokens, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

func (s *PostgresStore) PutCache(ctx context.Context, e *CacheEntry) error {
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO response_cache (route, cache_key, provider, model, response_json,
		   prompt_tokens, completion_tokens)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)
		 ON CONFLICT (route, cache_key) DO NOTHING`,
		e.Route, e.CacheKey, e.Provider, e.Model, e.ResponseJSON,
		e.PromptTokens, e.CompletionTokens)
	return err
}
