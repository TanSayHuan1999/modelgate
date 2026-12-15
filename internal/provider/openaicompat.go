package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAICompat is the passthrough provider for any upstream that
// speaks the OpenAI chat-completions API (OpenAI, OpenRouter, local
// model servers, and — in tests — the clearly-labelled stub upstream).
// It rebuilds the request from the normalised shape, swapping in the
// resolved model, and parses the standard response shape.
type OpenAICompat struct {
	BaseURL string // e.g. https://api.openai.com/v1
	APIKey  string
	Client  *http.Client
}

func (o *OpenAICompat) Name() string { return "openai-compat" }

func (o *OpenAICompat) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return &http.Client{Timeout: 120 * time.Second}
}

// ---- wire shapes ------------------------------------------------------

type oaiRequest struct {
	Model         string    `json:"model"`
	Messages      []Message `json:"messages"`
	Temperature   *float64  `json:"temperature,omitempty"`
	MaxTokens     *int      `json:"max_tokens,omitempty"`
	Stream        bool      `json:"stream,omitempty"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
}

type oaiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type oaiResponse struct {
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaiUsage `json:"usage"`
}

type oaiStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaiUsage `json:"usage"`
}

func (o *OpenAICompat) buildBody(req Request) ([]byte, error) {
	body := oaiRequest{
		Model:       req.Model,
		Messages:    req.Messages,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Stream:      req.Stream,
	}
	if req.Stream {
		// Ask for a final usage chunk; upstreams that don't support
		// stream_options ignore it and the gateway estimates instead.
		body.StreamOptions = &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: true}
	}
	return json.Marshal(body)
}

func (o *OpenAICompat) do(ctx context.Context, req Request) (*http.Response, error) {
	if o.BaseURL == "" {
		return nil, &UpstreamError{Err: fmt.Errorf("openai-compat provider not configured (OPENAI_COMPAT_BASE_URL empty)")}
	}
	raw, err := o.buildBody(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(o.BaseURL, "/")+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	resp, err := o.client().Do(httpReq)
	if err != nil {
		return nil, &UpstreamError{Err: err}
	}
	return resp, nil
}

func (o *OpenAICompat) Complete(ctx context.Context, req Request) (*Result, error) {
	resp, err := o.do(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &UpstreamError{StatusCode: resp.StatusCode, Body: string(b)}
	}
	var or oaiResponse
	if err := json.NewDecoder(resp.Body).Decode(&or); err != nil {
		return nil, &UpstreamError{Err: fmt.Errorf("decoding upstream response: %w", err)}
	}
	r := &Result{FinishReason: "stop"}
	if len(or.Choices) > 0 {
		r.Content = or.Choices[0].Message.Content
		if or.Choices[0].FinishReason != "" {
			r.FinishReason = or.Choices[0].FinishReason
		}
	}
	if or.Usage != nil {
		r.Usage = Usage{PromptTokens: or.Usage.PromptTokens, CompletionTokens: or.Usage.CompletionTokens}
	}
	return r, nil
}

// Stream forwards the upstream's SSE deltas in normalised form. The
// final usage chunk (when the upstream honours include_usage) rides
// on the Done event; otherwise Usage stays nil and the gateway
// estimates, flagged as an estimate.
func (o *OpenAICompat) Stream(ctx context.Context, req Request, ch chan<- StreamEvent) error {
	defer close(ch)
	resp, err := o.do(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &UpstreamError{StatusCode: resp.StatusCode, Body: string(b)}
	}
	var usage *Usage
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk oaiStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			u := Usage{PromptTokens: chunk.Usage.PromptTokens, CompletionTokens: chunk.Usage.CompletionTokens}
			usage = &u
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		ev := StreamEvent{Delta: chunk.Choices[0].Delta.Content}
		if chunk.Choices[0].FinishReason != nil {
			ev.FinishReason = *chunk.Choices[0].FinishReason
		}
		if ev.Delta != "" || ev.FinishReason != "" {
			ch <- ev
		}
	}
	if err := sc.Err(); err != nil {
		return &UpstreamError{Err: err}
	}
	ch <- StreamEvent{Done: true, Usage: usage}
	return nil
}
