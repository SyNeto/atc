// Capa delgada del inbox (plan "canal abierto"): rutas HTTP para los mensajes
// que el usuario manda a los agentes por Telegram. La lógica vive en
// internal/inbox; aquí solo auth, validación del wait y el View JSON congelado.
package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"atc/internal/store"
)

// InboxAPI es la parte del servicio de inbox que usan HTTP y MCP (la
// implementa internal/inbox, que aterriza en paralelo: interfaz mínima para no
// acoplar estas capas al paquete).
type InboxAPI interface {
	// ListUnacked lista los mensajes sin ack, del más viejo al más nuevo
	// (limit ≤ 0 = sin límite).
	ListUnacked(limit int) ([]store.InboxMsg, error)
	// Ack marca el mensaje como atendido; ErrNotFound si no existe.
	Ack(id string) (*store.InboxMsg, error)
	// Wait espera hasta timeout a que haya mensajes sin ack (long poll) y
	// regresa lo que haya al vencer, posiblemente vacío.
	Wait(ctx context.Context, timeout time.Duration) ([]store.InboxMsg, error)
}

// InboxFrom es el autor de un mensaje del inbox.
type InboxFrom struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// InboxView es la representación pública de un mensaje del inbox; este JSON es
// el contrato congelado del plan (HTTP y MCP devuelven exactamente esta forma).
type InboxView struct {
	ID               string    `json:"id"`
	From             InboxFrom `json:"from"`
	Text             string    `json:"text"`
	ReplyToMessageID int64     `json:"reply_to_message_id"`
	ThreadID         int64     `json:"thread_id"`
	CreatedAt        time.Time `json:"created_at"`
	Acked            bool      `json:"acked"`
}

// InboxToView convierte un mensaje del store a su forma pública.
func InboxToView(m *store.InboxMsg) InboxView {
	return InboxView{ID: m.ID, From: InboxFrom{ID: m.UserID, Name: m.UserName}, Text: m.Text,
		ReplyToMessageID: m.ReplyToMessageID, ThreadID: m.ThreadID, CreatedAt: m.CreatedAt,
		Acked: !m.AckedAt.IsZero()}
}

// GET /inbox?wait=N&unacked=1 : mensajes del usuario destinados a los agentes
// (un reply a un mensaje del propio bot o un mensaje que empieza con /t).
// Por decisión del plan siempre lista solo los mensajes SIN ack; unacked=1 es
// redundante pero se acepta para explicitar el default. Con wait=N (0-50,
// validado como getQuestion) hace long-poll y devuelve lo que haya al vencer.
func (s *Server) listInbox(w http.ResponseWriter, r *http.Request) {
	if s.Inbox == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "inbox no configurado"})
		return
	}
	wait := 0
	if v := r.URL.Query().Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "wait debe ser segundos (0-50)"})
			return
		}
		wait = min(n, 50)
	}
	var (
		msgs []store.InboxMsg
		err  error
	)
	if wait > 0 {
		msgs, err = s.Inbox.Wait(r.Context(), time.Duration(wait)*time.Second)
	} else {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		msgs, err = s.Inbox.ListUnacked(limit)
	}
	if err != nil {
		s.Log.Error("inbox: error al listar", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "error interno"})
		return
	}
	out := make([]InboxView, 0, len(msgs))
	for i := range msgs {
		out = append(out, InboxToView(&msgs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

// POST /inbox/{id}/ack : marca el mensaje como atendido (deja de listar).
func (s *Server) ackInbox(w http.ResponseWriter, r *http.Request) {
	if s.Inbox == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "inbox no configurado"})
		return
	}
	m, err := s.Inbox.Ack(r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "mensaje no encontrado"})
	case err != nil:
		s.Log.Error("inbox: error al ack", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "error interno"})
	default:
		writeJSON(w, http.StatusOK, InboxToView(m))
	}
}
