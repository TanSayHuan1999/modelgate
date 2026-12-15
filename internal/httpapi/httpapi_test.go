package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/TanSayHuan1999/modelgate/internal/gateway"
	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

type echoProvider struct{ name string }

func (e echoProvider) Name() string { return e.name }
func (e echoProvider) Complete(_ context.Context, req provider.Request) (*provider.Result, error) {
	return &provider.Result{
		Content:      "echo:" + req.Messages[len(req.Messages)-1].Content,
		FinishReason: "stop",
		Usage:        provider.Usage{PromptTokens: 3, CompletionTokens: 2},
	}, nil
}
func (e echoProvider) Stream(_ context.Context, req provider.Request, ch chan<- provider.StreamEvent) error {
	defer close(ch)
	ch <- provider.StreamEvent{Delta: "echo"}
	u := provider.Usage{PromptTokens: 3, CompletionTokens: 2}
	ch <- provider.StreamEvent{Done: true, Usage: &u}
	return nil
}

func testServer(t *testing.T) (*Server, *store.MemoryStore) {
	t.Helper()
	st := store.NewMemoryStore()
	gw := gateway.New(st, map[string]provider.Provider{
		"gemini": echoProvider{"gemini"}, "openai-compat": echoProvider{"openai-compat"},
	})
	gw.Logf = func(string, ...any) {}
	ctx := context.Background()
	route := store.Route{Name: "fast", Provider: "gemini", Model: "gemini-2.5-flash-lite"}
	if err := st.UpsertRoute(ctx, &route); err != nil {
		t.Fatal(err)
	}
	return &Server{Gateway: gw, Store: st, AdminToken: "test-admin"}, st
}

func doReq(t *testing.T, srv *Server, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	return rec
}

func TestChatEndToEnd(t *testing.T) {
	srv, _ := testServer(t)

	// No key → 401.
	rec := doReq(t, srv, "POST", "/v1/chat/completions", "", `{"model":"fast","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-auth status = %d, want 401", rec.Code)
	}

	// Create a key via the admin API (needs the admin token).
	rec = doReq(t, srv, "POST", "/admin/api/keys", "", `{"name":"e2e"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin no-token status = %d, want 401", rec.Code)
	}
	rec = doReq(t, srv, "POST", "/admin/api/keys", "test-admin", `{"name":"e2e"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key status = %d body %s", rec.Code, rec.Body)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	plaintext, _ := created["key"].(string)
	if !strings.HasPrefix(plaintext, "mg-") {
		t.Fatalf("created key = %v", created)
	}

	// Chat with the key → OpenAI-shaped response.
	rec = doReq(t, srv, "POST", "/v1/chat/completions", plaintext,
		`{"model":"fast","messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat status = %d body %s", rec.Code, rec.Body)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["object"] != "chat.completion" || resp["model"] != "fast" {
		t.Errorf("resp = %v", resp)
	}
	choices := resp["choices"].([]any)
	msg := choices[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "echo:hello" {
		t.Errorf("content = %v", msg["content"])
	}
	usage := resp["usage"].(map[string]any)
	if usage["total_tokens"].(float64) != 5 {
		t.Errorf("usage = %v", usage)
	}

	// Revoke → chat now 401s.
	keys, _ := srv.Store.ListKeys(context.Background())
	id := keys[0].ID
	rec = doReq(t, srv, "POST", "/admin/api/keys/"+strconv.FormatInt(id, 10)+"/revoke", "test-admin", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d", rec.Code)
	}
	rec = doReq(t, srv, "POST", "/v1/chat/completions", plaintext,
		`{"model":"fast","messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("post-revoke chat status = %d, want 401", rec.Code)
	}
}
