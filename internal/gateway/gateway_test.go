package gateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// stubProvider is a programmable provider.Provider for tests.
type stubProvider struct {
	name   string
	result *provider.Result
	err    error
	calls  int
	models []string
}

func (s *stubProvider) Name() string { return s.name }

func (s *stubProvider) Complete(_ context.Context, req provider.Request) (*provider.Result, error) {
	s.calls++
	s.models = append(s.models, req.Model)
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

func (s *stubProvider) Stream(_ context.Context, req provider.Request, ch chan<- provider.StreamEvent) error {
	defer close(ch)
	if s.err != nil {
		return s.err
	}
	ch <- provider.StreamEvent{Delta: s.result.Content}
	u := s.result.Usage
	ch <- provider.StreamEvent{Done: true, Usage: &u}
	return nil
}

func okResult(content string, prompt, completion int) *provider.Result {
	return &provider.Result{
		Content: content, FinishReason: "stop",
		Usage: provider.Usage{PromptTokens: prompt, CompletionTokens: completion},
	}
}

type fixture struct {
	gw     *Gateway
	st     *store.MemoryStore
	gemini *stubProvider
	compat *stubProvider
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st := store.NewMemoryStore()
	gem := &stubProvider{name: "gemini", result: okResult("from gemini", 10, 5)}
	comp := &stubProvider{name: "openai-compat", result: okResult("from compat", 11, 7)}
	gw := New(st, map[string]provider.Provider{"gemini": gem, "openai-compat": comp})
	gw.Logf = func(string, ...any) {}
	ctx := context.Background()
	for _, r := range []store.Route{
		{Name: "fast", Provider: "gemini", Model: "gemini-2.5-flash-lite",
			FallbackProvider: "openai-compat", FallbackModel: "gemini-2.5-flash-lite"},
		{Name: "smart", Provider: "gemini", Model: "gemini-2.5-flash"},
	} {
		r := r
		if err := st.UpsertRoute(ctx, &r); err != nil {
			t.Fatal(err)
		}
	}
	return &fixture{gw: gw, st: st, gemini: gem, compat: comp}
}

func (f *fixture) makeKey(t *testing.T, ratePerMin int, budget int64) (*store.APIKey, string) {
	t.Helper()
	plaintext, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	k := &store.APIKey{
		Name: "test", KeyHash: HashKey(plaintext),
		RateLimitPerMin: ratePerMin, MonthlyTokenBudget: budget,
	}
	if err := f.st.CreateKey(context.Background(), k); err != nil {
		t.Fatal(err)
	}
	return k, plaintext
}

func chatReq(model string) ChatRequest {
	return ChatRequest{Model: model, Messages: []provider.Message{{Role: "user", Content: "hi"}}}
}

func TestRoutingByRouteName(t *testing.T) {
	f := newFixture(t)
	key, _ := f.makeKey(t, 0, 0)
	resp, err := f.gw.Complete(context.Background(), key, chatReq("fast"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "from gemini" || resp.Route != "fast" || resp.Provider != "gemini" {
		t.Errorf("resp = %+v", resp)
	}
	if len(f.gemini.models) != 1 || f.gemini.models[0] != "gemini-2.5-flash-lite" {
		t.Errorf("gemini called with models %v", f.gemini.models)
	}
}

func TestRoutingDirectPassthrough(t *testing.T) {
	f := newFixture(t)
	key, _ := f.makeKey(t, 0, 0)
	// gemini-* direct → gemini provider
	if _, err := f.gw.Complete(context.Background(), key, chatReq("gemini-2.5-flash")); err != nil {
		t.Fatal(err)
	}
	// anything else direct → openai-compat
	resp, err := f.gw.Complete(context.Background(), key, chatReq("gpt-5-mini"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Provider != "openai-compat" || resp.Route != "direct" || resp.Content != "from compat" {
		t.Errorf("resp = %+v", resp)
	}
}

func TestFallbackOnStub500(t *testing.T) {
	f := newFixture(t)
	f.gemini.err = &provider.UpstreamError{StatusCode: 500, Body: "boom"}
	key, _ := f.makeKey(t, 0, 0)
	resp, err := f.gw.Complete(context.Background(), key, chatReq("fast"))
	if err != nil {
		t.Fatal(err)
	}
	if !resp.FallbackUsed || resp.Provider != "openai-compat" || resp.Content != "from compat" {
		t.Errorf("resp = %+v, want fallback serve from compat", resp)
	}
	logs, _ := f.st.RecentLogs(context.Background(), 10)
	if len(logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(logs))
	}
	l := logs[0]
	if !l.FallbackUsed || l.Provider != "openai-compat" || l.Status != "ok" {
		t.Errorf("log = %+v, want fallback_used ok entry", l)
	}
}

func TestNoFallbackOnClientError(t *testing.T) {
	f := newFixture(t)
	f.gemini.err = &provider.UpstreamError{StatusCode: 400, Body: "bad request"}
	key, _ := f.makeKey(t, 0, 0)
	_, err := f.gw.Complete(context.Background(), key, chatReq("fast"))
	if err == nil {
		t.Fatal("want error")
	}
	if f.compat.calls != 0 {
		t.Errorf("fallback called %d times on a 400, want 0", f.compat.calls)
	}
}

func TestRateLimit(t *testing.T) {
	f := newFixture(t)
	fixed := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	f.gw.Limiter.Now = func() time.Time { return fixed }
	key, _ := f.makeKey(t, 2, 0) // 2 requests/minute
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := f.gw.Complete(ctx, key, chatReq("fast")); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	_, err := f.gw.Complete(ctx, key, chatReq("fast"))
	var rl *RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want RateLimitError", err)
	}
	if rl.RetryAfter <= 0 {
		t.Errorf("RetryAfter = %d, want > 0", rl.RetryAfter)
	}
}

func TestBudgetStop(t *testing.T) {
	f := newFixture(t)
	key, _ := f.makeKey(t, 0, 10) // 10-token monthly budget; one call uses 15
	ctx := context.Background()
	if _, err := f.gw.Complete(ctx, key, chatReq("fast")); err != nil {
		t.Fatal(err)
	}
	_, err := f.gw.Complete(ctx, key, chatReq("fast"))
	var be *BudgetError
	if !errors.As(err, &be) {
		t.Fatalf("err = %v, want BudgetError", err)
	}
	if be.Used != 15 || be.Budget != 10 {
		t.Errorf("budget err = %+v, want used 15 of 10", be)
	}
	if f.gemini.calls != 1 {
		t.Errorf("provider called %d times, want 1 (second request stopped at the gate)", f.gemini.calls)
	}
}

func TestLedgerFields(t *testing.T) {
	f := newFixture(t)
	key, _ := f.makeKey(t, 0, 0)
	if _, err := f.gw.Complete(context.Background(), key, chatReq("fast")); err != nil {
		t.Fatal(err)
	}
	logs, _ := f.st.RecentLogs(context.Background(), 10)
	if len(logs) != 1 {
		t.Fatalf("logs = %d", len(logs))
	}
	l := logs[0]
	if l.APIKeyID != key.ID || l.Route != "fast" || l.Provider != "gemini" ||
		l.Model != "gemini-2.5-flash-lite" || l.PromptTokens != 10 || l.CompletionTokens != 5 ||
		l.Status != "ok" || l.CacheHit || l.FallbackUsed {
		t.Errorf("log = %+v", l)
	}
	// gemini-2.5-flash-lite is in the price table: 10 in @ $0.10/1M + 5 out @ $0.40/1M
	want := 10/1e6*0.10 + 5/1e6*0.40
	if diff := l.EstimatedCostUSD - want; diff > 1e-12 || diff < -1e-12 {
		t.Errorf("cost = %v, want ~%v", l.EstimatedCostUSD, want)
	}
}

func TestAuthenticate(t *testing.T) {
	f := newFixture(t)
	key, plaintext := f.makeKey(t, 0, 0)
	ctx := context.Background()
	got, err := f.gw.Authenticate(ctx, plaintext)
	if err != nil || got.ID != key.ID {
		t.Fatalf("auth ok case: got=%v err=%v", got, err)
	}
	if _, err := f.gw.Authenticate(ctx, "mg-bogus"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("bogus key err = %v, want ErrUnauthorized", err)
	}
	if err := f.st.RevokeKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.Authenticate(ctx, plaintext); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("revoked key err = %v, want ErrUnauthorized", err)
	}
}
