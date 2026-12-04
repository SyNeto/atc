// Command telegrammock es un mock standalone de la Bot API para el stage de
// pruebas (stage/). Sirve por HTTP los métodos que usa atc, de modo que el
// servicio completo puede probarse con TELEGRAM_API_BASE apuntando aquí:
// nunca toca la API real de Telegram y no necesita token verdadero.
//
// Además expone una API de administración para el smoke y las pruebas
// manuales del stage:
//
//	POST /admin/updates  — inyecta un update (callback_query, message…):
//	                       simula que un usuario respondió.
//	GET  /admin/calls?method=X — lista las llamadas recibidas (params incluidos).
//	POST /admin/reset    — borra llamadas, updates y temas.
//	GET  /healthz
//
// Variables: MOCK_ADDR (default ":8089") y MOCK_TOKEN (default el mismo que
// internal/telegram/telegramtest).
package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultToken = "123456:TEST-TOKEN-never-leak"

type call struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

type mock struct {
	token string

	mu      sync.Mutex
	calls   []call
	threads map[int]bool
	updates []map[string]any
	nextMsg int
	nextTh  int
	nextUp  int
	// wake despierta a los getUpdates en espera.
	wake chan struct{}
}

func newMock(token string) *mock {
	return &mock{token: token, threads: map[int]bool{},
		nextMsg: 100, nextTh: 10, wake: make(chan struct{}, 1)}
}

func (m *mock) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /admin/updates", m.pushUpdate)
	mux.HandleFunc("GET /admin/calls", m.listCalls)
	mux.HandleFunc("POST /admin/reset", m.reset)
	mux.HandleFunc("/", m.bot)
	return mux
}

func main() {
	addr := env("MOCK_ADDR", ":8089")
	token := env("MOCK_TOKEN", defaultToken)
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	log.Info("telegrammock", "addr", addr)
	if err := http.ListenAndServe(addr, newMock(token).handler()); err != nil {
		log.Error("telegrammock", "error", err.Error())
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// ---------- API del bot (lo que consume atc) ----------

func (m *mock) bot(w http.ResponseWriter, r *http.Request) {
	prefix := "/bot" + m.token + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		notFound(w)
		return
	}
	method := strings.TrimPrefix(r.URL.Path, prefix)
	var params map[string]any
	_ = json.NewDecoder(r.Body).Decode(&params)

	m.mu.Lock()
	m.calls = append(m.calls, call{Method: method, Params: params})
	m.mu.Unlock()
	slog.Info("bot call", "method", method)

	switch method {
	case "sendMessage":
		m.sendMessage(w, params)
	case "createForumTopic":
		m.createForumTopic(w, params)
	case "getUpdates":
		m.getUpdates(w, r, params)
	case "editMessageText", "answerCallbackQuery":
		writeOK(w, true)
	case "getMe":
		writeOK(w, map[string]any{"id": 987654, "is_bot": true,
			"first_name": "Mock", "username": "mock_bot"})
	default:
		notFound(w)
	}
}

func (m *mock) sendMessage(w http.ResponseWriter, params map[string]any) {
	if th, ok := params["message_thread_id"].(float64); ok && !m.hasThread(int(th)) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`))
		return
	}
	m.mu.Lock()
	m.nextMsg++
	id := m.nextMsg
	m.mu.Unlock()
	writeOK(w, map[string]any{"message_id": id})
}

func (m *mock) createForumTopic(w http.ResponseWriter, params map[string]any) {
	m.mu.Lock()
	m.nextTh++
	th := m.nextTh
	m.threads[th] = true
	m.mu.Unlock()
	writeOK(w, map[string]any{"message_thread_id": th, "name": params["name"]})
}

// getUpdates hace long polling: retiene la petición hasta el timeout o hasta
// que llegue un update, como la API real.
func (m *mock) getUpdates(w http.ResponseWriter, r *http.Request, params map[string]any) {
	off := 0
	if v, ok := params["offset"].(float64); ok {
		off = int(v)
	}
	wait := 0
	if v, ok := params["timeout"].(float64); ok {
		wait = int(v)
	}
	deadline := time.Now().Add(time.Duration(min(wait, 50)) * time.Second)
	for {
		m.mu.Lock()
		out := []any{}
		for _, u := range m.updates {
			if fnum(u["update_id"]) >= float64(off) {
				out = append(out, u)
			}
		}
		m.mu.Unlock()
		if len(out) > 0 || !time.Now().Before(deadline) {
			writeOK(w, out)
			return
		}
		select {
		case <-m.wake:
		case <-time.After(200 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}
}

func (m *mock) hasThread(id int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.threads[id]
}

// ---------- API de administración ----------

// pushUpdate inyecta un update tal cual (sin update_id; se lo asigna el mock).
func (m *mock) pushUpdate(w http.ResponseWriter, r *http.Request) {
	var u map[string]any
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil || u == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "body JSON inválido"})
		return
	}
	m.mu.Lock()
	m.nextUp++
	u["update_id"] = float64(m.nextUp)
	m.updates = append(m.updates, u)
	n := m.nextUp
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
	slog.Info("admin push", "update_id", n)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "update_id": n})
}

func (m *mock) listCalls(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Query().Get("method")
	m.mu.Lock()
	out := []call{}
	for _, c := range m.calls {
		if method == "" || c.Method == method {
			out = append(out, c)
		}
	}
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"calls": out})
}

func (m *mock) reset(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.calls, m.updates, m.threads = nil, nil, map[int]bool{}
	m.mu.Unlock()
	slog.Info("admin reset")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- helpers ----------

func fnum(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case string:
		f, _ := strconv.ParseFloat(n, 64)
		return f
	}
	return 0
}

func notFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"ok":false,"error_code":404,"description":"Not Found"}`))
}

func writeOK(w http.ResponseWriter, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
