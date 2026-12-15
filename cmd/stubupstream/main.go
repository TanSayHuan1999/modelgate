// stubupstream is a TEST STUB — a fake OpenAI-compatible upstream
// used only to prove modelgate's passthrough and fallback behaviour
// in tests and local smoke runs. It is NOT a real model provider and
// says so in every response it returns.
//
// Usage:
//
//	stubupstream -addr 127.0.0.1:8099          # canned completions
//	stubupstream -addr 127.0.0.1:8098 -fail    # HTTP 500 for everything
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
)

const stubText = "STUB UPSTREAM RESPONSE (test double — not a real model)"

func main() {
	addr := flag.String("addr", "127.0.0.1:8099", "listen address")
	fail := flag.Bool("fail", false, "return HTTP 500 for every request")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"stub":true}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if *fail {
			log.Printf("stubupstream: failing request on purpose (%s)", r.URL.Path)
			http.Error(w, `{"error":{"message":"stub upstream configured to fail"}}`, http.StatusInternalServerError)
			return
		}
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		log.Printf("stubupstream: chat completion model=%q stream=%v", body.Model, body.Stream)
		w.Header().Set("Content-Type", "application/json")
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			for _, delta := range []string{"STUB UPSTREAM ", "RESPONSE (test double)"} {
				chunk := map[string]any{
					"id": "chatcmpl-stub", "object": "chat.completion.chunk",
					"model":   body.Model,
					"choices": []map[string]any{{"index": 0, "delta": map[string]string{"content": delta}, "finish_reason": nil}},
				}
				raw, _ := json.Marshal(chunk)
				fmt.Fprintf(w, "data: %s\n\n", raw)
				if fl != nil {
					fl.Flush()
				}
			}
			final := map[string]any{
				"id": "chatcmpl-stub", "object": "chat.completion.chunk", "model": body.Model,
				"choices": []map[string]any{{"index": 0, "delta": map[string]string{}, "finish_reason": "stop"}},
				"usage":   map[string]int{"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18},
			}
			raw, _ := json.Marshal(final)
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", raw)
			if fl != nil {
				fl.Flush()
			}
			return
		}
		resp := map[string]any{
			"id": "chatcmpl-stub", "object": "chat.completion",
			"model": body.Model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]string{"role": "assistant", "content": stubText},
				"finish_reason": "stop",
			}},
			"usage": map[string]int{"prompt_tokens": 11, "completion_tokens": 7, "total_tokens": 18},
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if *fail {
			http.Error(w, "stub upstream configured to fail", http.StatusInternalServerError)
			return
		}
		http.Error(w, "stub upstream: not found", http.StatusNotFound)
	})

	log.Printf("stubupstream (TEST STUB) listening on %s fail=%v", *addr, *fail)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
