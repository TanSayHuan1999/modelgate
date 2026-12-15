// Package provider defines the upstream-provider abstraction: every
// provider translates between modelgate's normalised chat shape and its
// own wire format, so the gateway core never sees provider specifics.
package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Message is one chat message. Only text content is supported; the HTTP
// layer flattens multi-part content to its text parts before this point.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request is the normalised chat-completion request.
type Request struct {
	Model       string // resolved provider model (set by the gateway)
	Messages    []Message
	Temperature *float64
	MaxTokens   *int
	Stream      bool
}

// Usage is provider-reported token usage. Estimated is true when the
// numbers are a gateway-side estimate (provider omitted usage on a
// stream) rather than provider-reported counts.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	Estimated        bool
}

// Total is prompt + completion tokens.
func (u Usage) Total() int { return u.PromptTokens + u.CompletionTokens }

// Result is a completed (non-streamed) chat completion.
type Result struct {
	Content      string
	FinishReason string // OpenAI vocabulary: stop | length | content_filter
	Usage        Usage
}

// StreamEvent is one incremental piece of a streamed completion.
// Exactly one of Delta / Done carries meaning per event; the final
// event has Done=true and the accumulated Usage when known.
type StreamEvent struct {
	Delta        string
	FinishReason string
	Usage        *Usage
	Done         bool
}

// UpstreamError is a failed provider call. Retryable tells the gateway
// whether failing over to the route's fallback is sensible (5xx,
// 429 and transport/timeout errors are; other 4xx are not — the same
// request would fail there too, usually louder).
type UpstreamError struct {
	StatusCode int // 0 when the failure was transport-level
	Body       string
	Err        error
}

func (e *UpstreamError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("upstream transport error: %v", e.Err)
	}
	body := strings.TrimSpace(e.Body)
	if len(body) > 300 {
		body = body[:300]
	}
	return fmt.Sprintf("upstream HTTP %d: %s", e.StatusCode, body)
}

func (e *UpstreamError) Unwrap() error { return e.Err }

// Retryable reports whether failing over is sensible for this error.
func (e *UpstreamError) Retryable() bool {
	if e.StatusCode == 0 {
		return true // transport error / timeout
	}
	return e.StatusCode >= 500 || e.StatusCode == 429
}

// IsRetryable unwraps err to an *UpstreamError and reports retryability.
// Unknown errors are treated as non-retryable (fail loud, don't mask).
func IsRetryable(err error) bool {
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return ue.Retryable()
	}
	return false
}

// Provider is one upstream the gateway can call.
type Provider interface {
	// Name is the stable provider id stored in routes and the ledger
	// ("gemini", "openai-compat").
	Name() string
	// Complete runs a non-streaming completion.
	Complete(ctx context.Context, req Request) (*Result, error)
	// Stream runs a streaming completion, emitting events on ch until
	// it closes the channel. The returned error is the stream's final
	// failure, if any (events already emitted stay emitted).
	Stream(ctx context.Context, req Request, ch chan<- StreamEvent) error
}
