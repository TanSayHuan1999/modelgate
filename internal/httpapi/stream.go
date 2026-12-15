package httpapi

import (
	"net/http"

	"github.com/TanSayHuan1999/modelgate/internal/gateway"
	"github.com/TanSayHuan1999/modelgate/internal/store"
)

// Stage 1: streaming is not implemented yet — reject it explicitly
// rather than silently ignoring stream=true. Stage 2 replaces this
// file with the real SSE passthrough.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request, key *store.APIKey, req gateway.ChatRequest, includeUsage bool) {
	writeOAIError(w, http.StatusBadRequest, "invalid_request_error", "stream=true is not supported yet")
}
