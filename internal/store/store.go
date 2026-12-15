// Package store is modelgate's persistence: API keys, routes, the
// request ledger and the response cache. Two implementations —
// PostgreSQL (production) and in-memory (tests / no-DB local runs) —
// behind one interface so the gateway core is testable without a DB.
package store

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("not found")

// APIKey is one gateway key. Only the hash is ever stored.
type APIKey struct {
	ID                 int64
	Name               string
	KeyHash            string
	RateLimitPerMin    int
	MonthlyTokenBudget int64
	CreatedAt          time.Time
	RevokedAt          *time.Time
}

// Route maps a public route name to a provider+model with an
// optional single fallback.
type Route struct {
	Name             string
	Provider         string
	Model            string
	FallbackProvider string // "" = no fallback
	FallbackModel    string
	CacheEnabled     bool
}

// LogEntry is one request-ledger row.
type LogEntry struct {
	ID               int64
	APIKeyID         int64
	Route            string
	Provider         string
	Model            string
	PromptTokens     int
	CompletionTokens int
	LatencyMS        int
	Status           string // "ok" | "error"
	Error            string
	EstimatedCostUSD float64
	CacheHit         bool
	FallbackUsed     bool
	UsageEstimated   bool
	CreatedAt        time.Time
}

// CacheEntry is a stored exact-match response.
type CacheEntry struct {
	Route            string
	CacheKey         string
	Provider         string
	Model            string
	ResponseJSON     []byte
	PromptTokens     int
	CompletionTokens int
	CreatedAt        time.Time
}

// Dashboard aggregates for the admin UI.
type Dashboard struct {
	RequestsToday   int
	TokensToday     int64
	EstSpendToday   float64
	ErrorsToday     int
	CacheHitsToday  int
	SpendByRoute    []SpendRow
	SpendByProvider []SpendRow
}

type SpendRow struct {
	Name     string
	Requests int
	Tokens   int64
	EstSpend float64
}

type Store interface {
	// Keys
	CreateKey(ctx context.Context, k *APIKey) error
	GetKeyByHash(ctx context.Context, hash string) (*APIKey, error)
	ListKeys(ctx context.Context) ([]APIKey, error)
	RevokeKey(ctx context.Context, id int64) error

	// Routes
	GetRoute(ctx context.Context, name string) (*Route, error)
	ListRoutes(ctx context.Context) ([]Route, error)
	UpsertRoute(ctx context.Context, r *Route) error

	// Ledger
	WriteLog(ctx context.Context, e *LogEntry) error
	// MonthTokens sums prompt+completion tokens for a key since `since`.
	MonthTokens(ctx context.Context, apiKeyID int64, since time.Time) (int64, error)
	RecentLogs(ctx context.Context, limit int) ([]LogEntry, error)
	Dashboard(ctx context.Context, dayStart time.Time) (*Dashboard, error)

	// Cache
	GetCache(ctx context.Context, route, cacheKey string) (*CacheEntry, error)
	PutCache(ctx context.Context, e *CacheEntry) error
}
