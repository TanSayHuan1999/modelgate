// Package gateway is modelgate's core: it authenticates gateway keys,
// resolves routes, enforces rate limits and monthly budgets, calls
// providers with fallback, serves the exact-match cache, and writes
// the request ledger. The HTTP layer is a thin shell over this.
package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// ---- typed errors the HTTP layer maps to status codes ---------------

var ErrUnauthorized = errors.New("unauthorized")

type RateLimitError struct{ RetryAfter int }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limit exceeded, retry after %ds", e.RetryAfter)
}

type BudgetError struct {
	Used   int64
	Budget int64
}

func (e *BudgetError) Error() string {
	return fmt.Sprintf("monthly token budget exceeded (%d of %d tokens used)", e.Used, e.Budget)
}

// ---- request / response shapes ---------------------------------------

// ChatRequest is the gateway-level request (already parsed from the
// OpenAI wire shape by the HTTP layer).
type ChatRequest struct {
	Model       string // route name OR direct provider model
	Messages    []provider.Message
	Temperature *float64
	MaxTokens   *int
}

// ChatResponse is the normalised completion the HTTP layer renders
// back into the OpenAI wire shape.
type ChatResponse struct {
	Content      string
	FinishReason string
	Usage        provider.Usage
	Provider     string
	Model        string // provider model actually used
	Route        string // route name, or "direct" for passthrough
	CacheHit     bool
	FallbackUsed bool
}

// target is a resolved call destination.
type target struct {
	route            string // "direct" when not routed
	provider         string
	model            string
	fallbackProvider string
	fallbackModel    string
	cacheEnabled     bool
}

type Gateway struct {
	Store     store.Store
	Providers map[string]provider.Provider
	Limiter   *Limiter
	Now       func() time.Time
	Logf      func(format string, args ...any)
}

func New(st store.Store, providers map[string]provider.Provider) *Gateway {
	return &Gateway{
		Store:     st,
		Providers: providers,
		Limiter:   NewLimiter(),
		Now:       time.Now,
		Logf:      log.Printf,
	}
}

// Authenticate resolves a plaintext gateway key to its record.
// Revoked and unknown keys are both ErrUnauthorized.
func (g *Gateway) Authenticate(ctx context.Context, plaintext string) (*store.APIKey, error) {
	if plaintext == "" {
		return nil, ErrUnauthorized
	}
	key, err := g.Store.GetKeyByHash(ctx, HashKey(plaintext))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrUnauthorized
		}
		return nil, err
	}
	if key.RevokedAt != nil {
		return nil, ErrUnauthorized
	}
	return key, nil
}

// resolve turns the requested model string into a call target: a
// route name wins; anything else is a direct passthrough — gemini-*
// models go to the Gemini provider, everything else to the
// OpenAI-compatible upstream.
func (g *Gateway) resolve(ctx context.Context, requested string) (*target, error) {
	if r, err := g.Store.GetRoute(ctx, requested); err == nil {
		return &target{
			route: r.Name, provider: r.Provider, model: r.Model,
			fallbackProvider: r.FallbackProvider, fallbackModel: r.FallbackModel,
			cacheEnabled: r.CacheEnabled,
		}, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	prov := "openai-compat"
	if strings.HasPrefix(requested, "gemini") {
		prov = "gemini"
	}
	return &target{route: "direct", provider: prov, model: requested}, nil
}

// preflight runs rate-limit and budget checks, logging rejections.
// It returns the resolved target on success.
func (g *Gateway) preflight(ctx context.Context, key *store.APIKey, req ChatRequest) (*target, error) {
	t, err := g.resolve(ctx, req.Model)
	if err != nil {
		return nil, err
	}
	if ok, retryAfter := g.Limiter.Allow(key.ID, key.RateLimitPerMin); !ok {
		g.writeLog(ctx, key, t, nil, 0, "error", "rate_limited", false)
		return nil, &RateLimitError{RetryAfter: retryAfter}
	}
	if key.MonthlyTokenBudget > 0 {
		now := g.Now()
		monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		used, err := g.Store.MonthTokens(ctx, key.ID, monthStart)
		if err != nil {
			return nil, err
		}
		if used >= key.MonthlyTokenBudget {
			g.writeLog(ctx, key, t, nil, 0, "error", "budget_exceeded", false)
			return nil, &BudgetError{Used: used, Budget: key.MonthlyTokenBudget}
		}
	}
	return t, nil
}

// Complete runs a non-streaming completion: preflight -> cache ->
// provider (with fallback) -> ledger.
func (g *Gateway) Complete(ctx context.Context, key *store.APIKey, req ChatRequest) (*ChatResponse, error) {
	t, err := g.preflight(ctx, key, req)
	if err != nil {
		return nil, err
	}

	if t.cacheEnabled {
		if resp, hit := g.cacheLookup(ctx, t, req); hit {
			g.writeLog(ctx, key, t, resp, 0, "ok", "", false)
			return resp, nil
		}
	}

	start := g.Now()
	res, usedProvider, usedModel, fellBack, callErr := g.callWithFallback(ctx, t, provider.Request{
		Model: t.model, Messages: req.Messages,
		Temperature: req.Temperature, MaxTokens: req.MaxTokens,
	})
	latency := int(g.Now().Sub(start).Milliseconds())

	out := &ChatResponse{Provider: usedProvider, Model: usedModel, Route: t.route, FallbackUsed: fellBack}
	if callErr != nil {
		g.writeLog(ctx, key, t, out, latency, "error", callErr.Error(), fellBack)
		return nil, callErr
	}
	out.Content = res.Content
	out.FinishReason = res.FinishReason
	out.Usage = res.Usage
	g.writeLog(ctx, key, t, out, latency, "ok", "", fellBack)
	if t.cacheEnabled {
		g.cacheStore(ctx, t, req, out)
	}
	return out, nil
}

// callWithFallback runs the primary provider and, on a retryable
// failure, the route's fallback once. It returns the result plus
// which provider/model actually served (or failed last).
func (g *Gateway) callWithFallback(ctx context.Context, t *target, req provider.Request) (*provider.Result, string, string, bool, error) {
	prov, err := g.provider(t.provider)
	if err != nil {
		return nil, t.provider, t.model, false, err
	}
	res, err := prov.Complete(ctx, req)
	if err == nil {
		return res, t.provider, t.model, false, nil
	}
	if t.fallbackProvider == "" || !provider.IsRetryable(err) {
		return nil, t.provider, t.model, false, err
	}
	fb, ferr := g.provider(t.fallbackProvider)
	if ferr != nil {
		return nil, t.provider, t.model, false, err
	}
	req.Model = t.fallbackModel
	res2, err2 := fb.Complete(ctx, req)
	if err2 != nil {
		return nil, t.fallbackProvider, t.fallbackModel, true, err2
	}
	return res2, t.fallbackProvider, t.fallbackModel, true, nil
}

func (g *Gateway) provider(name string) (provider.Provider, error) {
	p, ok := g.Providers[name]
	if !ok {
		return nil, &provider.UpstreamError{Err: fmt.Errorf("provider %q not configured", name)}
	}
	return p, nil
}

// ---- ledger -----------------------------------------------------------

func (g *Gateway) writeLog(ctx context.Context, key *store.APIKey, t *target, resp *ChatResponse, latencyMS int, status, errText string, fellBack bool) {
	e := &store.LogEntry{
		APIKeyID:     key.ID,
		Route:        t.route,
		Status:       status,
		Error:        errText,
		LatencyMS:    latencyMS,
		FallbackUsed: fellBack,
	}
	if resp != nil {
		e.Provider = resp.Provider
		e.Model = resp.Model
		e.PromptTokens = resp.Usage.PromptTokens
		e.CompletionTokens = resp.Usage.CompletionTokens
		e.UsageEstimated = resp.Usage.Estimated
		e.CacheHit = resp.CacheHit
		e.EstimatedCostUSD = provider.EstimateCostUSD(resp.Model, resp.Usage.PromptTokens, resp.Usage.CompletionTokens)
		if e.CacheHit {
			e.EstimatedCostUSD = 0 // a hit costs no upstream tokens
		}
	} else {
		e.Provider = t.provider
		e.Model = t.model
	}
	if err := g.Store.WriteLog(ctx, e); err != nil {
		g.Logf("modelgate: writing request log: %v", err)
	}
}

// ---- exact-match cache --------------------------------------------------

// cacheKeyFor hashes route + messages (the spec'd key material).
// Temperature/max_tokens are deliberately NOT part of the key.
func cacheKeyFor(route string, messages []provider.Message) string {
	raw, _ := json.Marshal(struct {
		Route    string             `json:"route"`
		Messages []provider.Message `json:"messages"`
	}{route, messages})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type cachedPayload struct {
	Content      string `json:"content"`
	FinishReason string `json:"finish_reason"`
}

func (g *Gateway) cacheLookup(ctx context.Context, t *target, req ChatRequest) (*ChatResponse, bool) {
	entry, err := g.Store.GetCache(ctx, t.route, cacheKeyFor(t.route, req.Messages))
	if err != nil {
		return nil, false
	}
	var p cachedPayload
	if err := json.Unmarshal(entry.ResponseJSON, &p); err != nil {
		return nil, false
	}
	return &ChatResponse{
		Content: p.Content, FinishReason: p.FinishReason,
		Usage:    provider.Usage{PromptTokens: entry.PromptTokens, CompletionTokens: entry.CompletionTokens},
		Provider: entry.Provider, Model: entry.Model, Route: t.route,
		CacheHit: true,
	}, true
}

func (g *Gateway) cacheStore(ctx context.Context, t *target, req ChatRequest, resp *ChatResponse) {
	raw, err := json.Marshal(cachedPayload{Content: resp.Content, FinishReason: resp.FinishReason})
	if err != nil {
		return
	}
	entry := &store.CacheEntry{
		Route: t.route, CacheKey: cacheKeyFor(t.route, req.Messages),
		Provider: resp.Provider, Model: resp.Model, ResponseJSON: raw,
		PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens,
	}
	if err := g.Store.PutCache(ctx, entry); err != nil {
		g.Logf("modelgate: writing response cache: %v", err)
	}
}
