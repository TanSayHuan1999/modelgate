package gateway

import (
	"context"
	"strings"

	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// StreamEvent is one piece of a streamed completion, as emitted to
// the HTTP layer: a content delta, or the terminal finish.
type StreamEvent struct {
	Delta        string
	FinishReason string
}

// StreamOutcome is the final accounting of a streamed request,
// written to the ledger when the stream ends.
type StreamOutcome struct {
	Usage        provider.Usage
	Provider     string
	Model        string
	Route        string
	FinishReason string
	CacheHit     bool
	FallbackUsed bool

	accumulated string // full completion text (cache storage, estimates)
	emitted     bool   // any delta reached the client (fallback gate)
}

// Stream runs a streaming completion. Deltas go to emit as they
// arrive. Fallback rules: if the primary fails BEFORE any delta was
// emitted and the error is retryable, the fallback streams instead
// (the client never sees the failure). A failure mid-stream is
// final — bytes already sent can't be unsent — and is returned after
// the ledger write.
//
// Usage: taken from the provider's final usage report when present.
// When the provider omits it, tokens are estimated (chars/4, the
// usual rough heuristic) and flagged Usage.Estimated so the ledger
// never passes an estimate off as an exact count.
func (g *Gateway) Stream(ctx context.Context, key *store.APIKey, req ChatRequest, emit func(StreamEvent) error) (*StreamOutcome, error) {
	t, err := g.preflight(ctx, key, req)
	if err != nil {
		return nil, err
	}

	if t.cacheEnabled {
		if resp, hit := g.cacheLookup(ctx, t, req); hit {
			out := &StreamOutcome{
				Usage: resp.Usage, Provider: resp.Provider, Model: resp.Model,
				Route: t.route, FinishReason: resp.FinishReason, CacheHit: true,
			}
			if err := emit(StreamEvent{Delta: resp.Content}); err != nil {
				return out, err
			}
			if err := emit(StreamEvent{FinishReason: resp.FinishReason}); err != nil {
				return out, err
			}
			g.writeLog(ctx, key, t, &ChatResponse{
				Usage: resp.Usage, Provider: resp.Provider, Model: resp.Model,
				Route: t.route, CacheHit: true,
			}, 0, "ok", "", false)
			return out, nil
		}
	}

	start := g.Now()
	out, callErr := g.streamWithFallback(ctx, t, req, emit)
	latency := int(g.Now().Sub(start).Milliseconds())

	resp := &ChatResponse{
		Usage: out.Usage, Provider: out.Provider, Model: out.Model,
		Route: t.route, FallbackUsed: out.FallbackUsed,
	}
	if callErr != nil {
		g.writeLog(ctx, key, t, resp, latency, "error", callErr.Error(), out.FallbackUsed)
		return out, callErr
	}
	g.writeLog(ctx, key, t, resp, latency, "ok", "", out.FallbackUsed)
	if t.cacheEnabled && out.accumulated != "" {
		g.cacheStore(ctx, t, req, &ChatResponse{
			Content: out.accumulated, FinishReason: out.FinishReason,
			Usage: out.Usage, Provider: out.Provider, Model: out.Model, Route: t.route,
		})
	}
	return out, nil
}

// streamWithFallback runs one provider stream, retrying on the
// fallback when the primary dies before producing output.
func (g *Gateway) streamWithFallback(ctx context.Context, t *target, req ChatRequest, emit func(StreamEvent) error) (*StreamOutcome, error) {
	out := &StreamOutcome{Provider: t.provider, Model: t.model, Route: t.route}
	err := g.streamOnce(ctx, t.provider, t.model, req, emit, out)
	if err == nil {
		return out, nil
	}
	if out.emitted || t.fallbackProvider == "" || !provider.IsRetryable(err) {
		return out, err
	}
	// Primary failed before any output: fail over transparently.
	out.FallbackUsed = true
	out.Provider = t.fallbackProvider
	out.Model = t.fallbackModel
	out.accumulated = ""
	err = g.streamOnce(ctx, t.fallbackProvider, t.fallbackModel, req, emit, out)
	if err != nil {
		return out, err
	}
	return out, nil
}

func (g *Gateway) streamOnce(ctx context.Context, providerName, model string, req ChatRequest, emit func(StreamEvent) error, out *StreamOutcome) error {
	prov, err := g.provider(providerName)
	if err != nil {
		return err
	}
	ch := make(chan provider.StreamEvent, 16)
	errCh := make(chan error, 1)
	go func() {
		errCh <- prov.Stream(ctx, provider.Request{
			Model: model, Messages: req.Messages,
			Temperature: req.Temperature, MaxTokens: req.MaxTokens, Stream: true,
		}, ch)
	}()
	var usage *provider.Usage
	finish := ""
	for ev := range ch {
		if ev.Done {
			usage = ev.Usage
			continue
		}
		if ev.Delta != "" {
			out.accumulated += ev.Delta
			out.emitted = true
			if err := emit(StreamEvent{Delta: ev.Delta}); err != nil {
				return err
			}
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
	}
	if err := <-errCh; err != nil {
		return err
	}
	if finish == "" {
		finish = "stop"
	}
	out.FinishReason = finish
	if err := emit(StreamEvent{FinishReason: finish}); err != nil {
		return err
	}
	if usage != nil {
		out.Usage = *usage
	} else {
		out.Usage = provider.Usage{
			PromptTokens:     EstimateTokens(messagesText(req.Messages)),
			CompletionTokens: EstimateTokens(out.accumulated),
			Estimated:        true,
		}
	}
	return nil
}

// EstimateTokens is the rough chars/4 heuristic, used ONLY when a
// provider omits usage on a stream — and always flagged as an
// estimate in the ledger.
func EstimateTokens(s string) int {
	n := (len(s) + 3) / 4
	if n == 0 && s != "" {
		return 1
	}
	return n
}

func messagesText(msgs []provider.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString(m.Content)
		sb.WriteString("\n")
	}
	return sb.String()
}
