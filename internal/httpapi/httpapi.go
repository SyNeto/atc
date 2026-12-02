// Package httpapi expone /healthz, /notify, /questions, /admin/seen y monta el handler MCP.
package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agent-notify/internal/ask"
	"agent-notify/internal/notify"
	"agent-notify/internal/store"
)

const maxBody = 64 << 10

type Deps struct {
	Notify   *notify.Service
	Ask      *ask.Service
	Poller   *ask.Poller
	APIToken string
	MCP      http.Handler // puede ser nil (tests)
	Log      *slog.Logger
}

type Server struct {
	Deps
	apiToken []byte
}

func New(d Deps) http.Handler {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Server{Deps: d, apiToken: []byte(d.APIToken)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("POST /notify", s.auth(http.HandlerFunc(s.notify)))
	mux.Handle("POST /questions", s.auth(http.HandlerFunc(s.createQuestion)))
	mux.Handle("GET /questions", s.auth(http.HandlerFunc(s.listQuestions)))
	mux.Handle("GET /questions/{id}", s.auth(http.HandlerFunc(s.getQuestion)))
	mux.Handle("POST /questions/{id}/ack", s.auth(http.HandlerFunc(s.ackQuestion)))
	mux.Handle("DELETE /questions/{id}", s.auth(http.HandlerFunc(s.cancelQuestion)))
	mux.Handle("GET /admin/seen", s.auth(http.HandlerFunc(s.seen)))
	if d.MCP != nil {
		mux.Handle("/mcp", s.auth(d.MCP))
	}
	return mux
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), s.apiToken) != 1 {
			s.Log.Warn("auth rechazada", "path", r.URL.Path, "remote", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", `Bearer realm="agent-notify"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{"ok": true, "configured": s.Notify.ChatID() != ""}
	if s.Poller != nil {
		out["poller"] = s.Poller.Status()
	}
	writeJSON(w, http.StatusOK, out)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "JSON inválido: " + err.Error()})
		return false
	}
	return true
}

func (s *Server) notify(w http.ResponseWriter, r *http.Request) {
	var req notify.Request
	if !decode(w, r, &req) {
		return
	}
	res, err := s.Notify.Notify(r.Context(), "http", req)
	switch {
	case errors.Is(err, notify.ErrInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
	case errors.Is(err, notify.ErrNotConfigured):
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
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

func (s *Server) askErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ask.ErrInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
	case errors.Is(err, notify.ErrNotConfigured):
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "pregunta no encontrada"})
	default:
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
	}
}

func (s *Server) createQuestion(w http.ResponseWriter, r *http.Request) {
	var req ask.Request
	if !decode(w, r, &req) {
		return
	}
	q, err := s.Ask.Ask(r.Context(), "http", req)
	if err != nil {
		s.askErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ask.ToView(q))
}

// GET /questions/{id}?wait=N : si está pendiente, espera hasta N s (máx. 50) a que se resuelva.
func (s *Server) getQuestion(w http.ResponseWriter, r *http.Request) {
	wait := 0
	if v := r.URL.Query().Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "wait debe ser segundos (0-50)"})
			return
		}
		wait = n
	}
	q, err := s.Ask.Get(r.Context(), r.PathValue("id"), time.Duration(wait)*time.Second)
	if err != nil {
		s.askErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ask.ToView(q))
}

// GET /questions?status=answered&unacked=1&agent=…&project=…&limit=…
func (s *Server) listQuestions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	unacked := q.Get("unacked") == "1" || q.Get("unacked") == "true"
	qs, err := s.Ask.List(store.Filter{Status: q.Get("status"), Unacked: unacked,
		Agent: q.Get("agent"), Project: q.Get("project"), Limit: limit})
	if err != nil {
		s.askErr(w, err)
		return
	}
	out := make([]ask.View, 0, len(qs))
	for _, x := range qs {
		out = append(out, ask.ToView(x))
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": out})
}

func (s *Server) ackQuestion(w http.ResponseWriter, r *http.Request) {
	q, err := s.Ask.Ack(r.PathValue("id"))
	if err != nil {
		s.askErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ask.ToView(q))
}

func (s *Server) cancelQuestion(w http.ResponseWriter, r *http.Request) {
	q, err := s.Ask.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.askErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ask.ToView(q))
}

// GET /admin/seen?listen=N : escucha N s (máx. 80) y lista chats y usuarios vistos.
// Sirve para obtener TELEGRAM_CHAT_ID y los ids de TELEGRAM_ALLOWED_USER_IDS.
func (s *Server) seen(w http.ResponseWriter, r *http.Request) {
	if n, _ := strconv.Atoi(r.URL.Query().Get("listen")); n > 0 && s.Poller != nil {
		d := time.Duration(min(n, 80)) * time.Second
		s.Poller.Listen(d)
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return
		}
	}
	chats, users, err := s.Ask.Seen()
	if err != nil {
		s.askErr(w, err)
		return
	}
	if chats == nil {
		chats = []store.SeenChat{}
	}
	if users == nil {
		users = []store.SeenUser{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": chats, "users": users})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
