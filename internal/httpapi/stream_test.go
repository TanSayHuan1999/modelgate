package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamingEndToEnd(t *testing.T) {
	srv, _ := testServer(t)

	// Make a key through the admin API.
	rec := doReq(t, srv, "POST", "/admin/api/keys", "test-admin", `{"name":"stream"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key: %d", rec.Code)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	plaintext := created["key"].(string)

	rec = doReq(t, srv, "POST", "/v1/chat/completions", plaintext,
		`{"model":"fast","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d body %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{"chat.completion.chunk", `"content":"echo"`, `"role":"assistant"`, "data: [DONE]"} {
		if !strings.Contains(body, want) {
			t.Errorf("stream body missing %q\nbody: %s", want, body)
		}
	}
	if strings.Contains(body, `"usage"`) {
		t.Errorf("usage chunk present without stream_options.include_usage\nbody: %s", body)
	}

	rec = doReq(t, srv, "POST", "/v1/chat/completions", plaintext,
		`{"model":"fast","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hello"}]}`)
	body = rec.Body.String()
	if !strings.Contains(body, `"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}`) {
		t.Errorf("usage chunk missing with include_usage\nbody: %s", body)
	}
}

func TestAdminUILoginAndPages(t *testing.T) {
	srv, _ := testServer(t)
	handler := srv.Routes()

	// Dashboard without a session → redirect to login.
	req := httptest.NewRequest("GET", "/admin", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/admin/login") {
		t.Fatalf("unauth /admin = %d → %s, want redirect to login", rec.Code, rec.Header().Get("Location"))
	}

	// Wrong token → login page with an error, no cookie.
	req = httptest.NewRequest("POST", "/admin/login", strings.NewReader("token=wrong"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "doesn&#39;t match") {
		t.Errorf("wrong-token login body missing error: %.200s", rec.Body)
	}

	// Right token → session cookie + redirect.
	req = httptest.NewRequest("POST", "/admin/login", strings.NewReader("token=test-admin"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login = %d, want redirect", rec.Code)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "mg_admin" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no session cookie set")
	}

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("/admin"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Requests today") {
		t.Errorf("dashboard = %d, body has dashboard: %v", rec.Code, strings.Contains(rec.Body.String(), "Requests today"))
	}
	if rec := get("/admin/routes"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "fast") {
		t.Errorf("routes page = %d", rec.Code)
	}

	// Create a key through the UI: the plaintext shows exactly here.
	req = httptest.NewRequest("POST", "/admin/keys", strings.NewReader("name=ui-key&rate_limit_per_min=10&monthly_token_budget=0"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "mg-") || !strings.Contains(rec.Body.String(), "will not be shown again") {
		t.Errorf("ui key create = %d, shows key once: %v", rec.Code, strings.Contains(rec.Body.String(), "will not be shown again"))
	}
	if rec := get("/admin/keys"); strings.Contains(rec.Body.String(), "will not be shown again") {
		t.Error("keys list page must not re-show key material")
	}
	if rec := get("/admin/logs"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Latest 100 requests") {
		t.Errorf("logs page = %d", rec.Code)
	}
}
