// Package httpapi is modelgate's HTTP shell: the OpenAI-compatible
// chat endpoint, health check, the admin key-management API, and
// (stage 2) the server-rendered admin UI. All logic lives in the
// gateway package; this layer only translates wire shapes.
package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TanSayHuan1999/modelgate/internal/gateway"
	"github.com/TanSayHuan1999/modelgate/internal/provider"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

type Server struct {
	Gateway    *gateway.Gateway
	Store      store.Store
	AdminToken string

	// Admin-UI sessions (in-memory; a restart logs everyone out).
	sessionsMu sync.Mutex
	sessions   map[string]time.Time
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	// Key-management API (Bearer ADMIN_TOKEN).
	mux.HandleFunc("POST /admin/api/keys", s.adminAuth(s.handleCreateKey))
	mux.HandleFunc("GET /admin/api/keys", s.adminAuth(s.handleListKeys))
	mux.HandleFunc("POST /admin/api/keys/{id}/revoke", s.adminAuth(s.handleRevokeKey))
	s.registerUI(mux)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- OpenAI wire shapes -------------------------------------------------

type chatRequestBody struct {
	Model         string        `json:"model"`
	Messages      []wireMessage `json:"messages"`
	Temperature   *float64      `json:"temperature"`
	MaxTokens     *int          `json:"max_tokens"`
	Stream        bool          `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

// wireMessage accepts content as a plain string or as an array of
// content parts; only text parts are supported (flattened).
type wireMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func (m wireMessage) flatten() (provider.Message, error) {
	switch c := m.Content.(type) {
	case string:
		return provider.Message{Role: m.Role, Content: c}, nil
	case []any:
		var sb strings.Builder
		for _, part := range c {
			pm, ok := part.(map[string]any)
			if !ok {
				return provider.Message{}, fmt.Errorf("unsupported content part")
			}
			if pm["type"] != "text" {
				return provider.Message{}, fmt.Errorf("only text content parts are supported")
			}
			text, _ := pm["text"].(string)
			sb.WriteString(text)
		}
		return provider.Message{Role: m.Role, Content: sb.String()}, nil
	default:
		return provider.Message{}, fmt.Errorf("content must be a string or an array of text parts")
	}
}

type usageJSON struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func usageOf(u provider.Usage) usageJSON {
	return usageJSON{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.PromptTokens + u.CompletionTokens,
	}
}

func newCompletionID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "chatcmpl-" + hex.EncodeToString(b)
}

// ---- chat endpoint -------------------------------------------------------

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	key, err := s.authenticate(w, r)
	if err != nil {
		return // authenticate already wrote the error
	}
	var body chatRequestBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeOAIError(w, http.StatusBadRequest, "invalid_request_error", "request body is not valid JSON")
		return
	}
	if body.Model == "" {
		writeOAIError(w, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if len(body.Messages) == 0 {
		writeOAIError(w, http.StatusBadRequest, "invalid_request_error", "messages must not be empty")
		return
	}
	msgs := make([]provider.Message, 0, len(body.Messages))
	for _, wm := range body.Messages {
		m, err := wm.flatten()
		if err != nil {
			writeOAIError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		msgs = append(msgs, m)
	}
	req := gateway.ChatRequest{
		Model: body.Model, Messages: msgs,
		Temperature: body.Temperature, MaxTokens: body.MaxTokens,
	}

	if body.Stream {
		s.handleStream(w, r, key, req, body.StreamOptions != nil && body.StreamOptions.IncludeUsage)
		return
	}

	resp, err := s.Gateway.Complete(r.Context(), key, req)
	if err != nil {
		writeGatewayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      newCompletionID(),
		"object":  "chat.completion",
		"created": s.Gateway.Now().Unix(),
		"model":   body.Model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]string{"role": "assistant", "content": resp.Content},
			"finish_reason": finishOrStop(resp.FinishReason),
		}},
		"usage": usageOf(resp.Usage),
	})
}

func finishOrStop(fr string) string {
	if fr == "" {
		return "stop"
	}
	return fr
}

// authenticate extracts and validates the Bearer gateway key.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (*store.APIKey, error) {
	auth := r.Header.Get("Authorization")
	plaintext := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	if plaintext == auth || plaintext == "" {
		writeOAIError(w, http.StatusUnauthorized, "authentication_error", "missing or malformed Authorization header")
		return nil, gateway.ErrUnauthorized
	}
	key, err := s.Gateway.Authenticate(r.Context(), plaintext)
	if err != nil {
		if errors.Is(err, gateway.ErrUnauthorized) {
			writeOAIError(w, http.StatusUnauthorized, "authentication_error", "invalid or revoked gateway key")
			return nil, err
		}
		writeOAIError(w, http.StatusInternalServerError, "server_error", "internal error")
		return nil, err
	}
	return key, nil
}

// writeGatewayError maps gateway errors onto OpenAI-shaped errors.
func writeGatewayError(w http.ResponseWriter, err error) {
	var rl *gateway.RateLimitError
	var be *gateway.BudgetError
	var ue *provider.UpstreamError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(rl.RetryAfter))
		writeOAIError(w, http.StatusTooManyRequests, "rate_limit_error", err.Error())
	case errors.As(err, &be):
		writeOAIError(w, http.StatusPaymentRequired, "insufficient_quota", err.Error())
	case errors.As(err, &ue):
		status := http.StatusBadGateway
		if ue.StatusCode == http.StatusTooManyRequests {
			status = http.StatusTooManyRequests
		}
		writeOAIError(w, status, "upstream_error", err.Error())
	default:
		writeOAIError(w, http.StatusInternalServerError, "server_error", "internal error")
	}
}

// ---- admin key-management API ----------------------------------------------

func (s *Server) adminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.AdminToken == "" {
			writeOAIError(w, http.StatusServiceUnavailable, "server_error", "admin is disabled (ADMIN_TOKEN not set)")
			return
		}
		got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.AdminToken)) != 1 {
			writeOAIError(w, http.StatusUnauthorized, "authentication_error", "invalid admin token")
			return
		}
		next(w, r)
	}
}

type createKeyBody struct {
	Name               string `json:"name"`
	RateLimitPerMin    int    `json:"rate_limit_per_min"`
	MonthlyTokenBudget int64  `json:"monthly_token_budget"`
}

// handleCreateKey issues a key. The plaintext is returned ONCE, in
// this response; only its hash is stored.
func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var body createKeyBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
		writeOAIError(w, http.StatusBadRequest, "invalid_request_error", "name is required")
		return
	}
	plaintext, err := gateway.GenerateKey()
	if err != nil {
		writeOAIError(w, http.StatusInternalServerError, "server_error", "key generation failed")
		return
	}
	k := &store.APIKey{
		Name: body.Name, KeyHash: gateway.HashKey(plaintext),
		RateLimitPerMin: body.RateLimitPerMin, MonthlyTokenBudget: body.MonthlyTokenBudget,
	}
	if err := s.Store.CreateKey(r.Context(), k); err != nil {
		writeOAIError(w, http.StatusInternalServerError, "server_error", "storing key failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": k.ID, "name": k.Name, "key": plaintext,
		"rate_limit_per_min": k.RateLimitPerMin, "monthly_token_budget": k.MonthlyTokenBudget,
		"created_at": k.CreatedAt,
	})
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Store.ListKeys(r.Context())
	if err != nil {
		writeOAIError(w, http.StatusInternalServerError, "server_error", "listing keys failed")
		return
	}
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyJSON(k))
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeOAIError(w, http.StatusBadRequest, "invalid_request_error", "bad key id")
		return
	}
	if err := s.Store.RevokeKey(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeOAIError(w, http.StatusNotFound, "invalid_request_error", "key not found or already revoked")
			return
		}
		writeOAIError(w, http.StatusInternalServerError, "server_error", "revoking key failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "revoked": true})
}

// keyJSON renders a key WITHOUT any key material (hashes stay server-side too).
func keyJSON(k store.APIKey) map[string]any {
	m := map[string]any{
		"id": k.ID, "name": k.Name,
		"rate_limit_per_min": k.RateLimitPerMin, "monthly_token_budget": k.MonthlyTokenBudget,
		"created_at": k.CreatedAt, "revoked": k.RevokedAt != nil,
	}
	if k.RevokedAt != nil {
		m["revoked_at"] = *k.RevokedAt
	}
	return m
}

// ---- helpers -----------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeOAIError writes the OpenAI error envelope.
func writeOAIError(w http.ResponseWriter, status int, typ, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"message": message, "type": typ, "code": nil},
	})
}
