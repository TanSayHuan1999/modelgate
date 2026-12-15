package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/TanSayHuan1999/modelgate/internal/gateway"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// handleStream serves stream=true as server-sent events in the
// OpenAI chunk shape: a role chunk, one chunk per delta, a finish
// chunk, an optional usage chunk (when the client asked with
// stream_options.include_usage), then [DONE].
//
// Error timing matters: if the gateway fails before the first byte
// (auth-adjacent checks, rate limit, budget, upstream down with no
// fallback), the client still gets a proper HTTP error status. Once
// bytes are flowing the status is committed, so a mid-stream failure
// is delivered as an SSE error object instead.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request, key *store.APIKey, req gateway.ChatRequest, includeUsage bool) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeOAIError(w, http.StatusInternalServerError, "server_error", "streaming unsupported by this server")
		return
	}
	id := newCompletionID()
	created := s.Gateway.Now().Unix()
	sentHeaders := false
	sentRole := false

	writeChunk := func(delta map[string]any, finish any, usage any) error {
		if !sentHeaders {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.WriteHeader(http.StatusOK)
			sentHeaders = true
		}
		chunk := map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created,
			"model": req.Model,
			"choices": []map[string]any{{
				"index": 0, "delta": delta, "finish_reason": finish,
			}},
		}
		if usage != nil {
			chunk["usage"] = usage
		}
		raw, _ := json.Marshal(chunk)
		if _, err := w.Write([]byte("data: " + string(raw) + "\n\n")); err != nil {
			return err
		}
		fl.Flush()
		return nil
	}

	emit := func(ev gateway.StreamEvent) error {
		if ev.Delta != "" {
			if !sentRole {
				if err := writeChunk(map[string]any{"role": "assistant"}, nil, nil); err != nil {
					return err
				}
				sentRole = true
			}
			return writeChunk(map[string]any{"content": ev.Delta}, nil, nil)
		}
		if ev.FinishReason != "" {
			if !sentRole {
				if err := writeChunk(map[string]any{"role": "assistant"}, nil, nil); err != nil {
					return err
				}
				sentRole = true
			}
			return writeChunk(map[string]any{}, ev.FinishReason, nil)
		}
		return nil
	}

	outcome, err := s.Gateway.Stream(r.Context(), key, req, emit)
	if err != nil {
		if !sentHeaders {
			writeGatewayError(w, err)
			return
		}
		// Mid-stream failure: status already committed — send an
		// SSE error object and close.
		raw, _ := json.Marshal(map[string]any{
			"error": map[string]any{"message": err.Error(), "type": "upstream_error", "code": nil},
		})
		_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
		fl.Flush()
		return
	}
	if includeUsage && outcome != nil {
		// OpenAI carries stream usage in a final chunk with no choices.
		if !sentHeaders {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			sentHeaders = true
		}
		chunk := map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created,
			"model": req.Model, "choices": []map[string]any{},
			"usage": usageOf(outcome.Usage),
		}
		raw, _ := json.Marshal(chunk)
		_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	fl.Flush()
}
