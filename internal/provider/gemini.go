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

// Gemini is the native Google Gemini provider: it translates the
// normalised chat shape to generateContent requests and back,
// including usage extraction from usageMetadata.
type Gemini struct {
	APIKey  string
	BaseURL string // default https://generativelanguage.googleapis.com
	Client  *http.Client
}

func (g *Gemini) Name() string { return "gemini" }

func (g *Gemini) base() string {
	if g.BaseURL != "" {
		return strings.TrimSuffix(g.BaseURL, "/")
	}
	return "https://generativelanguage.googleapis.com"
}

func (g *Gemini) client() *http.Client {
	if g.Client != nil {
		return g.Client
	}
	return &http.Client{Timeout: 120 * time.Second}
}

// ---- wire shapes ----------------------------------------------------

type geminiPart struct {
	Text string `json:"text"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiGenConfig struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
}

type geminiRequest struct {
	SystemInstruction *geminiContent   `json:"systemInstruction,omitempty"`
	Contents          []geminiContent  `json:"contents"`
	GenerationConfig  *geminiGenConfig `json:"generationConfig,omitempty"`
}

type geminiUsage struct {
	PromptTokenCount     int `json:"promptTokenCount"`
	CandidatesTokenCount int `json:"candidatesTokenCount"`
	TotalTokenCount      int `json:"totalTokenCount"`
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata geminiUsage `json:"usageMetadata"`
}

// ---- translation (pure, golden-tested) -------------------------------

// TranslateRequest converts a normalised request into a Gemini
// generateContent body. System messages fold into systemInstruction;
// assistant turns become Gemini "model" turns.
func TranslateRequest(req Request) geminiRequest {
	out := geminiRequest{}
	var system []string
	for _, m := range req.Messages {
		switch m.Role {
		case "system", "developer":
			system = append(system, m.Content)
		case "assistant":
			out.Contents = append(out.Contents, geminiContent{
				Role: "model", Parts: []geminiPart{{Text: m.Content}}})
		default: // user and anything else rides as a user turn
			out.Contents = append(out.Contents, geminiContent{
				Role: "user", Parts: []geminiPart{{Text: m.Content}}})
		}
	}
	if len(system) > 0 {
		out.SystemInstruction = &geminiContent{
			Parts: []geminiPart{{Text: strings.Join(system, "\n\n")}}}
	}
	if req.Temperature != nil || req.MaxTokens != nil {
		out.GenerationConfig = &geminiGenConfig{
			Temperature: req.Temperature, MaxOutputTokens: req.MaxTokens}
	}
	return out
}

// TranslateResponse converts a Gemini response into the normalised
// result, mapping finish reasons into the OpenAI vocabulary.
func TranslateResponse(resp geminiResponse) *Result {
	r := &Result{FinishReason: "stop"}
	if len(resp.Candidates) > 0 {
		c := resp.Candidates[0]
		var sb strings.Builder
		for _, p := range c.Content.Parts {
			sb.WriteString(p.Text)
		}
		r.Content = sb.String()
		r.FinishReason = MapFinishReason(c.FinishReason)
	}
	r.Usage = Usage{
		PromptTokens:     resp.UsageMetadata.PromptTokenCount,
		CompletionTokens: resp.UsageMetadata.CandidatesTokenCount,
	}
	return r
}

// MapFinishReason maps Gemini finish reasons to OpenAI's.
func MapFinishReason(g string) string {
	switch g {
	case "STOP":
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "PROHIBITED_CONTENT", "SPII", "BLOCKLIST":
		return "content_filter"
	default:
		return "stop"
	}
}

// ---- calls ------------------------------------------------------------

func (g *Gemini) url(model, verb string) string {
	return fmt.Sprintf("%s/v1beta/models/%s:%s", g.base(), model, verb)
}

func (g *Gemini) do(ctx context.Context, model, verb string, body any, query string) (*http.Response, error) {
	if g.APIKey == "" {
		return nil, &UpstreamError{StatusCode: 0, Err: fmt.Errorf("gemini provider not configured (GEMINI_API_KEY empty)")}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	u := g.url(model, verb)
	if query != "" {
		u += "?" + query
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", g.APIKey)
	resp, err := g.client().Do(httpReq)
	if err != nil {
		return nil, &UpstreamError{Err: err}
	}
	return resp, nil
}

func readErrBody(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(b)
}

func (g *Gemini) Complete(ctx context.Context, req Request) (*Result, error) {
	resp, err := g.do(ctx, req.Model, "generateContent", TranslateRequest(req), "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &UpstreamError{StatusCode: resp.StatusCode, Body: readErrBody(resp)}
	}
	var gr geminiResponse
	if err := json.NewDecoder(resp.Body).Decode(&gr); err != nil {
		return nil, &UpstreamError{Err: fmt.Errorf("decoding gemini response: %w", err)}
	}
	return TranslateResponse(gr), nil
}

// Stream calls streamGenerateContent with alt=sse and translates each
// event into a delta. Gemini repeats usageMetadata across events; the
// last one seen wins and rides on the Done event.
func (g *Gemini) Stream(ctx context.Context, req Request, ch chan<- StreamEvent) error {
	defer close(ch)
	resp, err := g.do(ctx, req.Model, "streamGenerateContent", TranslateRequest(req), "alt=sse")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &UpstreamError{StatusCode: resp.StatusCode, Body: readErrBody(resp)}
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
		var gr geminiResponse
		if err := json.Unmarshal([]byte(data), &gr); err != nil {
			continue // partial JSON at a chunk boundary — skip, next event carries full text deltas
		}
		if gr.UsageMetadata.TotalTokenCount > 0 {
			u := Usage{
				PromptTokens:     gr.UsageMetadata.PromptTokenCount,
				CompletionTokens: gr.UsageMetadata.CandidatesTokenCount,
			}
			usage = &u
		}
		if len(gr.Candidates) == 0 {
			continue
		}
		var sb strings.Builder
		for _, p := range gr.Candidates[0].Content.Parts {
			sb.WriteString(p.Text)
		}
		ev := StreamEvent{Delta: sb.String()}
		if fr := gr.Candidates[0].FinishReason; fr != "" {
			ev.FinishReason = MapFinishReason(fr)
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
