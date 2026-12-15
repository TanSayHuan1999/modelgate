package gateway

import (
	"context"
	"strings"
	"testing"

	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// noUsageProvider streams deltas but never reports usage.
type noUsageProvider struct{ name string }

func (n noUsageProvider) Name() string { return n.name }
func (n noUsageProvider) Complete(_ context.Context, req provider.Request) (*provider.Result, error) {
	return &provider.Result{Content: "full answer", FinishReason: "stop",
		Usage: provider.Usage{PromptTokens: 4, CompletionTokens: 3}}, nil
}
func (n noUsageProvider) Stream(_ context.Context, req provider.Request, ch chan<- provider.StreamEvent) error {
	defer close(ch)
	ch <- provider.StreamEvent{Delta: "full "}
	ch <- provider.StreamEvent{Delta: "answer"}
	ch <- provider.StreamEvent{Done: true, Usage: nil}
	return nil
}

func collectEmit(buf *strings.Builder) func(StreamEvent) error {
	return func(ev StreamEvent) error {
		buf.WriteString(ev.Delta)
		return nil
	}
}

func TestStreamSuccess(t *testing.T) {
	f := newFixture(t)
	key, _ := f.makeKey(t, 0, 0)
	var buf strings.Builder
	out, err := f.gw.Stream(context.Background(), key, chatReq("fast"), collectEmit(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != "from gemini" {
		t.Errorf("streamed %q, want %q", buf.String(), "from gemini")
	}
	if out.Usage.PromptTokens != 10 || out.Usage.CompletionTokens != 5 || out.Usage.Estimated {
		t.Errorf("usage = %+v, want provider-reported 10/5", out.Usage)
	}
	logs, _ := f.st.RecentLogs(context.Background(), 10)
	if len(logs) != 1 || logs[0].Status != "ok" || logs[0].UsageEstimated {
		t.Errorf("logs = %+v", logs)
	}
}

func TestStreamFallbackBeforeFirstDelta(t *testing.T) {
	f := newFixture(t)
	f.gemini.err = &provider.UpstreamError{StatusCode: 503, Body: "down"}
	key, _ := f.makeKey(t, 0, 0)
	var buf strings.Builder
	out, err := f.gw.Stream(context.Background(), key, chatReq("fast"), collectEmit(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != "from compat" || !out.FallbackUsed {
		t.Errorf("buf=%q out=%+v, want transparent fallback", buf.String(), out)
	}
}

func TestStreamUsageEstimateWhenProviderOmits(t *testing.T) {
	st := store.NewMemoryStore()
	gw := New(st, map[string]provider.Provider{
		"gemini": noUsageProvider{"gemini"}, "openai-compat": noUsageProvider{"openai-compat"},
	})
	gw.Logf = func(string, ...any) {}
	ctx := context.Background()
	route := store.Route{Name: "fast", Provider: "gemini", Model: "gemini-3.5-flash-lite"}
	if err := st.UpsertRoute(ctx, &route); err != nil {
		t.Fatal(err)
	}
	plaintext, _ := GenerateKey()
	key := &store.APIKey{Name: "t", KeyHash: HashKey(plaintext)}
	if err := st.CreateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	out, err := gw.Stream(ctx, key, chatReq("fast"), collectEmit(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if buf.String() != "full answer" {
		t.Errorf("buf = %q", buf.String())
	}
	if !out.Usage.Estimated {
		t.Errorf("usage = %+v, want Estimated=true", out.Usage)
	}
	if out.Usage.CompletionTokens != EstimateTokens("full answer") || out.Usage.PromptTokens == 0 {
		t.Errorf("estimated usage = %+v", out.Usage)
	}
	logs, _ := st.RecentLogs(ctx, 10)
	if len(logs) != 1 || !logs[0].UsageEstimated {
		t.Errorf("log must flag estimated usage: %+v", logs)
	}
}

func TestCacheHitSkipsUpstream(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	cached := store.Route{Name: "cached", Provider: "gemini", Model: "gemini-2.5-flash-lite",
		CacheEnabled: true}
	if err := f.st.UpsertRoute(ctx, &cached); err != nil {
		t.Fatal(err)
	}
	key, _ := f.makeKey(t, 0, 0)

	first, err := f.gw.Complete(ctx, key, chatReq("cached"))
	if err != nil {
		t.Fatal(err)
	}
	if first.CacheHit {
		t.Error("first request must not be a cache hit")
	}
	second, err := f.gw.Complete(ctx, key, chatReq("cached"))
	if err != nil {
		t.Fatal(err)
	}
	if !second.CacheHit {
		t.Error("second identical request must be a cache hit")
	}
	if f.gemini.calls != 1 {
		t.Errorf("provider called %d times, want 1", f.gemini.calls)
	}
	if second.Content != first.Content {
		t.Errorf("cached content %q != original %q", second.Content, first.Content)
	}
	// A different message is a different cache key → upstream again.
	if _, err := f.gw.Complete(ctx, key, ChatRequest{
		Model: "cached", Messages: []provider.Message{{Role: "user", Content: "different"}},
	}); err != nil {
		t.Fatal(err)
	}
	if f.gemini.calls != 2 {
		t.Errorf("provider called %d times after a different message, want 2", f.gemini.calls)
	}
	// Ledger: the hit is logged as a hit with zero estimated cost.
	logs, _ := f.st.RecentLogs(ctx, 10)
	var hits int
	for _, l := range logs {
		if l.CacheHit {
			hits++
			if l.EstimatedCostUSD != 0 {
				t.Errorf("cache-hit log cost = %v, want 0", l.EstimatedCostUSD)
			}
		}
	}
	if hits != 1 {
		t.Errorf("cache-hit log rows = %d, want 1 (of %d rows)", hits, len(logs))
	}
}

func TestStreamCacheHit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	cached := store.Route{Name: "cached", Provider: "gemini", Model: "gemini-2.5-flash-lite",
		CacheEnabled: true}
	if err := f.st.UpsertRoute(ctx, &cached); err != nil {
		t.Fatal(err)
	}
	key, _ := f.makeKey(t, 0, 0)
	if _, err := f.gw.Complete(ctx, key, chatReq("cached")); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	out, err := f.gw.Stream(ctx, key, chatReq("cached"), collectEmit(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if !out.CacheHit || buf.String() != "from gemini" {
		t.Errorf("out=%+v buf=%q, want streamed cache hit", out, buf.String())
	}
	if f.gemini.calls != 1 {
		t.Errorf("provider called %d times, want 1", f.gemini.calls)
	}
}
