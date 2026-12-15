// modelgate — "One endpoint for every model."
//
// A self-hosted, OpenAI-compatible LLM gateway: named routes over
// multiple providers, automatic fallback, per-key rate limits and
// monthly budgets, and a full request/cost ledger.
package main

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/TanSayHuan1999/modelgate/internal/config"
	"github.com/TanSayHuan1999/modelgate/internal/gateway"
	"github.com/TanSayHuan1999/modelgate/internal/httpapi"
	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
	"github.com/TanSayHuan1999/modelgate/migrations"
)

// seedRoutes mirrors the SQL seed for the in-memory store.
// (3.5-generation models: the dev Gemini account 404s the 2.5 ones.)
var seedRoutes = []store.Route{
	{Name: "fast", Provider: "gemini", Model: "gemini-3.5-flash-lite",
		FallbackProvider: "openai-compat", FallbackModel: "gemini-3.5-flash-lite"},
	{Name: "smart", Provider: "gemini", Model: "gemini-3.5-flash"},
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	var st store.Store
	if cfg.DatabaseURL != "" {
		pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
		if err != nil {
			log.Fatalf("connecting to postgres: %v", err)
		}
		defer pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		for _, sql := range []string{migrations.InitSQL, migrations.CacheSQL} {
			if _, err := pool.Exec(ctx, sql); err != nil {
				cancel()
				log.Fatalf("applying migrations: %v", err)
			}
		}
		cancel()
		st = &store.PostgresStore{Pool: pool}
	} else {
		log.Print("WARNING: DATABASE_URL empty — using the in-memory store; keys, routes and the ledger will not survive a restart")
		mem := store.NewMemoryStore()
		for i := range seedRoutes {
			if err := mem.UpsertRoute(context.Background(), &seedRoutes[i]); err != nil {
				log.Fatalf("seeding routes: %v", err)
			}
		}
		st = mem
	}

	providers := map[string]provider.Provider{
		"gemini":        &provider.Gemini{APIKey: cfg.GeminiAPIKey, BaseURL: cfg.GeminiBaseURL},
		"openai-compat": &provider.OpenAICompat{BaseURL: cfg.OpenAICompatBaseURL, APIKey: cfg.OpenAICompatAPIKey},
	}
	if cfg.GeminiAPIKey == "" {
		log.Print("WARNING: GEMINI_API_KEY empty — the gemini provider will error until it is set")
	}
	if cfg.OpenAICompatBaseURL == "" {
		log.Print("WARNING: OPENAI_COMPAT_BASE_URL empty — the openai-compat provider will error until it is set")
	}
	if cfg.AdminToken == "" {
		log.Print("WARNING: ADMIN_TOKEN empty — the admin API and UI are disabled")
	}

	gw := gateway.New(st, providers)
	srv := &httpapi.Server{Gateway: gw, Store: st, AdminToken: cfg.AdminToken}
	addr := ":" + cfg.Port
	log.Printf("modelgate listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, srv.Routes()))
}
