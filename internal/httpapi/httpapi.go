// Package httpapi expone /healthz, /notify y monta el handler MCP.
package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"agent-notify/internal/notify"
)

const maxBody = 64 << 10

type Server struct {
	svc      *notify.Service
	apiToken []byte
	log      *slog.Logger
}

// New arma el mux. mcp puede ser nil (tests del API).
func New(svc *notify.Service, apiToken string, mcp http.Handler, log *slog.Logger) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{svc: svc, apiToken: []byte(apiToken), log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("POST /notify", s.auth(http.HandlerFunc(s.notify)))
	if mcp != nil {
		mux.Handle("/mcp", s.auth(mcp))
	}
	return mux
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), s.apiToken) != 1 {
			s.log.Warn("auth rechazada", "path", r.URL.Path, "remote", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", `Bearer realm="agent-notify"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) notify(w http.ResponseWriter, r *http.Request) {
	var req notify.Request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "JSON inválido: " + err.Error()})
		return
	}
	res, err := s.svc.Notify(r.Context(), "http", req)
	switch {
	case errors.Is(err, notify.ErrInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
	default:
		out := map[string]any{"ok": true, "message_id": res.MessageID}
		if res.ThreadID != 0 {
			out["thread_id"] = res.ThreadID
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
