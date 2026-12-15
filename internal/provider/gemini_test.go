package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Golden fixture: the exact generateContent body the translation must
// produce for a system+user+assistant+user conversation.
const goldenRequestJSON = `{
  "systemInstruction": {"parts": [{"text": "You are terse."}]},
  "contents": [
    {"role": "user", "parts": [{"text": "hi"}]},
    {"role": "model", "parts": [{"text": "hello"}]},
    {"role": "user", "parts": [{"text": "again"}]}
  ],
  "generationConfig": {"temperature": 0.2, "maxOutputTokens": 64}
}`

func TestTranslateRequestGolden(t *testing.T) {
	temp := 0.2
	maxTok := 64
	got, err := json.Marshal(TranslateRequest(Request{
		Model: "gemini-2.5-flash-lite",
		Messages: []Message{
			{Role: "system", Content: "You are terse."},
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hello"},
			{Role: "user", Content: "again"},
		},
		Temperature: &temp, MaxTokens: &maxTok,
	}))
	if err != nil {
		t.Fatal(err)
	}
	var gotV, wantV any
	if err := json.Unmarshal(got, &gotV); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(goldenRequestJSON), &wantV); err != nil {
		t.Fatal(err)
	}
	gotRaw, _ := json.Marshal(gotV)
	wantRaw, _ := json.Marshal(wantV)
	if string(gotRaw) != string(wantRaw) {
		t.Errorf("translated request mismatch\n got: %s\nwant: %s", gotRaw, wantRaw)
	}
}

const goldenResponseJSON = `{
  "candidates": [{
    "content": {"role": "model", "parts": [{"text": "Hello "}, {"text": "world"}]},
    "finishReason": "STOP"
  }],
  "usageMetadata": {"promptTokenCount": 9, "candidatesTokenCount": 4, "totalTokenCount": 13}
}`

func TestTranslateResponseGolden(t *testing.T) {
	var gr geminiResponse
	if err := json.Unmarshal([]byte(goldenResponseJSON), &gr); err != nil {
		t.Fatal(err)
	}
	res := TranslateResponse(gr)
	if res.Content != "Hello world" {
		t.Errorf("content = %q, want %q", res.Content, "Hello world")
	}
	if res.FinishReason != "stop" {
		t.Errorf("finish = %q, want stop", res.FinishReason)
	}
	if res.Usage.PromptTokens != 9 || res.Usage.CompletionTokens != 4 {
		t.Errorf("usage = %+v, want 9/4", res.Usage)
	}
}

func TestMapFinishReason(t *testing.T) {
	cases := map[string]string{
		"STOP": "stop", "MAX_TOKENS": "length", "SAFETY": "content_filter", "": "stop",
	}
	for in, want := range cases {
		if got := MapFinishReason(in); got != want {
			t.Errorf("MapFinishReason(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestGeminiCompleteAgainstFakeServer exercises the full HTTP path of
// the adapter against a local fake — no real API involved.
func TestGeminiCompleteAgainstFakeServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/v1beta/models/gemini-2.5-flash-lite:generateContent") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("missing api key header")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(goldenResponseJSON))
	}))
	defer srv.Close()

	g := &Gemini{APIKey: "test-key", BaseURL: srv.URL}
	res, err := g.Complete(context.Background(), Request{
		Model:    "gemini-2.5-flash-lite",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "Hello world" || res.Usage.Total() != 13 {
		t.Errorf("res = %+v", res)
	}
}

func TestGeminiUpstreamErrorIsRetryableOn500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"boom"}}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	g := &Gemini{APIKey: "k", BaseURL: srv.URL}
	_, err := g.Complete(context.Background(), Request{
		Model: "gemini-2.5-flash-lite", Messages: []Message{{Role: "user", Content: "x"}},
	})
	if err == nil || !IsRetryable(err) {
		t.Fatalf("err = %v, want retryable upstream error", err)
	}
}
