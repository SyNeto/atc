// Sección del store para el inbox del canal abierto usuario→agente
// (docs/plans/inbox-delegacion.md): los mensajes que el humano manda a los
// agentes (reply a un mensaje del bot o /t …) se guardan aquí y los agentes
// los consumen por pull (internal/inbox.Service). En v1 no se borran filas:
// el ack solo marca acked_at.
package store

import (
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// InboxMsg es un mensaje del canal abierto, tal como llegó de Telegram.
type InboxMsg struct {
	ID               string    `json:"id"`
	TeamID           string    `json:"team_id,omitempty"`
	ChatID           string    `json:"chat_id"`
	ThreadID         int       `json:"thread_id"`
	UserID           int64     `json:"user_id"`
	UserName         string    `json:"user_name"`
	Text             string    `json:"text"`
	ReplyToMessageID int       `json:"reply_to_message_id"`
	CreatedAt        time.Time `json:"created_at"`
	AckedAt          time.Time `json:"acked_at,omitzero"` // cero = sin ack
}

const inboxCols = `id, team_id, chat_id, thread_id, user_id, user_name, text, reply_to_message_id, created_at, acked_at`

func scanInbox(r scanner) (*InboxMsg, error) {
	var m InboxMsg
	var created, acked int64
	err := r.Scan(&m.ID, &m.TeamID, &m.ChatID, &m.ThreadID, &m.UserID, &m.UserName, &m.Text,
		&m.ReplyToMessageID, &created, &acked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.CreatedAt = time.Unix(created, 0).UTC()
	if acked > 0 {
		m.AckedAt = time.Unix(acked, 0).UTC()
	}
	return &m, nil
}

// InboxAdd inserta el mensaje y regresa el id asignado. El texto se guarda tal
// cual (decisión congelada: no se limpia el comando /t). Si m.CreatedAt es
// cero se usa la hora actual; los tests lo fijan para controlar el orden.
func (s *Store) InboxAdd(m InboxMsg) (string, error) {
	id, err := genID()
	if err != nil {
		return "", err
	}
	createdAt := m.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	_, err = s.db.Exec(`INSERT INTO inbox(id, team_id, chat_id, thread_id, user_id, user_name, text,
		reply_to_message_id, created_at, acked_at) VALUES(?,?,?,?,?,?,?,?,?,0)`,
		id, m.TeamID, m.ChatID, m.ThreadID, m.UserID, m.UserName, m.Text, m.ReplyToMessageID, createdAt.UTC().Unix())
	if err != nil {
		return "", err
	}
	return id, nil
}

// InboxListUnacked regresa los mensajes sin ack, del más viejo al más nuevo
// (rowid desempata los creados en el mismo segundo, igual que en questions).
// limit ≤ 0 = sin límite (SQLite: LIMIT -1); positivo, techo 1000.
func (s *Store) InboxListUnacked(limit int) ([]InboxMsg, error) {
	// limit ≤ 0 = sin límite (SQLite: LIMIT -1); positivo, techo 1000.
	limit = min(limit, 1000)
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.db.Query(`SELECT ` + inboxCols + ` FROM inbox WHERE acked_at = 0
		ORDER BY created_at ASC, rowid ASC LIMIT ` + strconv.Itoa(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboxMsg
	for rows.Next() {
		m, err := scanInbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// InboxAck marca el mensaje como consumido por el agente. Regresa true solo
// si existía y seguía sin ack (re-ack de lo ya ackeado regresa false y no
// toca acked_at); id inexistente también regresa false, sin error.
func (s *Store) InboxAck(id string) (bool, error) {
	res, err := s.db.Exec(`UPDATE inbox SET acked_at = ? WHERE id = ? AND acked_at = 0`,
		time.Now().UTC().Unix(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// InboxGet regresa el mensaje (con o sin ack); ErrNotFound si no existe.
func (s *Store) InboxGet(id string) (InboxMsg, error) {
	m, err := scanInbox(s.db.QueryRow(`SELECT `+inboxCols+` FROM inbox WHERE id = ?`, id))
	if err != nil {
		return InboxMsg{}, err
	}
	return *m, nil
}
