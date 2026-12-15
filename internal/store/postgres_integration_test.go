package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/TanSayHuan1999/modelgate/migrations"
)

// Integration test against a real PostgreSQL. Skipped unless
// MODELGATE_TEST_DATABASE_URL points at a scratch database (the
// migrations are idempotent, but the test truncates the tables).
func TestPostgresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("MODELGATE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("MODELGATE_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, sql := range []string{migrations.InitSQL, migrations.CacheSQL} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("migration: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, `TRUNCATE api_keys, request_log, response_cache RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	st := &PostgresStore{Pool: pool}

	k := &APIKey{Name: "it", KeyHash: "hash-it", RateLimitPerMin: 60, MonthlyTokenBudget: 1000}
	if err := st.CreateKey(ctx, k); err != nil {
		t.Fatal(err)
	}
	if k.ID == 0 {
		t.Fatal("key id not assigned")
	}
	got, err := st.GetKeyByHash(ctx, "hash-it")
	if err != nil || got.Name != "it" {
		t.Fatalf("get key: %v %+v", err, got)
	}

	// Seeded routes come from the migration.
	r, err := st.GetRoute(ctx, "fast")
	if err != nil {
		t.Fatal(err)
	}
	if r.Provider != "gemini" || r.FallbackProvider != "openai-compat" {
		t.Errorf("seeded fast route = %+v", r)
	}

	e := &LogEntry{APIKeyID: k.ID, Route: "fast", Provider: "gemini",
		Model: "gemini-2.5-flash-lite", PromptTokens: 10, CompletionTokens: 5,
		Status: "ok", EstimatedCostUSD: 0.000003}
	if err := st.WriteLog(ctx, e); err != nil {
		t.Fatal(err)
	}
	used, err := st.MonthTokens(ctx, k.ID, time.Now().Add(-time.Hour))
	if err != nil || used != 15 {
		t.Errorf("month tokens = %d, %v; want 15", used, err)
	}

	ce := &CacheEntry{Route: "fast", CacheKey: "abc", Provider: "gemini",
		Model: "gemini-2.5-flash-lite", ResponseJSON: []byte(`{"content":"x","finish_reason":"stop"}`),
		PromptTokens: 10, CompletionTokens: 5}
	if err := st.PutCache(ctx, ce); err != nil {
		t.Fatal(err)
	}
	gotC, err := st.GetCache(ctx, "fast", "abc")
	if err != nil || gotC.PromptTokens != 10 {
		t.Errorf("cache = %+v, %v", gotC, err)
	}

	d, err := st.Dashboard(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if d.RequestsToday != 1 || len(d.SpendByRoute) != 1 {
		t.Errorf("dashboard = %+v", d)
	}

	if err := st.RevokeKey(ctx, k.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetKeyByHash(ctx, "hash-it")
	if got.RevokedAt == nil {
		t.Error("key not revoked")
	}
}
