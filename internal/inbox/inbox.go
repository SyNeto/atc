// Package inbox implementa el canal abierto usuario→agente
// (docs/plans/inbox-delegacion.md): captura los mensajes que el humano manda
// a los agentes (reply a un mensaje del propio bot, o un comando /t …), los
// persiste vía store y los entrega a los agentes por pull: Add inserta y
// despierta a los Wait; el HTTP/MCP (fase 2) hace el long-poll con
// wait_seconds 0–50, igual que en las preguntas.
package inbox

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"atc/internal/store"
	"atc/internal/telegram"
)

// MaxWait es el techo de la espera de Wait: el mismo de ask (wait_seconds
// 0–50 en HTTP y MCP).
const MaxWait = 50 * time.Second

// defaultListLimit es el límite de la lista interna de Wait.
const defaultListLimit = 100

// Service persiste y entrega los mensajes del canal abierto sobre el store.
type Service struct {
	st  *store.Store
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex
	wakeers []chan struct{} // un Wait suscrito por canal buffered; Add despierta

	listenMu sync.Mutex
	listen   func(time.Duration) // hook opcional: fuerza al poller a escuchar
}

// NewService crea el servicio sobre el store.
func NewService(st *store.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{st: st, log: log, now: time.Now}
}

// SetListen conecta el servicio con el poller: cada Wait pide escuchar
// durante su timeout, así que un /t del usuario se captura al instante aunque
// el poller esté en on-demand sin preguntas pendientes (POLL_MODE on-demand).
// Llamarla después de crear el poller.
func (s *Service) SetListen(f func(time.Duration)) {
	s.listenMu.Lock()
	defer s.listenMu.Unlock()
	s.listen = f
}

// DiscardAudited deja rastro en el audit de un reply descartado por el router
// (p. ej. etiqueta pura sin contenido): solo origen y razón, nunca el texto.
func (s *Service) DiscardAudited(m *telegram.Message, reason string) {
	userID := int64(0)
	if m.From != nil {
		userID = m.From.ID
	}
	replyTo := 0
	if m.ReplyToMessage != nil {
		replyTo = m.ReplyToMessage.MessageID
	}
	if err := s.st.Audit(store.AuditEntry{At: s.now(),
		Actor:  "telegram:" + strconv.FormatInt(userID, 10),
		Action: "inbox.discarded", Target: strconv.Itoa(m.MessageID),
		Detail: `{"reason":` + strconv.Quote(reason) + `,"reply_to":` +
			strconv.Itoa(replyTo) + `}`}); err != nil {
		s.log.Error("inbox: no se pudo auditar el descarte", "msg", m.MessageID, "error", err.Error())
	}
	s.log.Info("inbox: reply descartado (solo etiquetas)", "msg", m.MessageID, "reply_to", replyTo)
}

// Add inserta el mensaje en el inbox (el texto va tal cual, decisión
// congelada) y despierta a los que esperan en Wait. Regresa el mensaje con el
// id y la fecha que le asignó el store.
func (s *Service) Add(ctx context.Context, m store.InboxMsg) (store.InboxMsg, error) {
	id, err := s.st.InboxAdd(m)
	if err != nil {
		return m, err
	}
	m.ID = id
	if m.CreatedAt.IsZero() {
		m.CreatedAt = s.now().UTC()
	}
	s.log.Info("inbox", "id", id, "chat_id", m.ChatID, "user_id", m.UserID,
		"reply_to", m.ReplyToMessageID)
	s.wake()
	return m, nil
}

// ListUnacked regresa los mensajes sin ack, del más viejo al más nuevo
// (limit ≤ 0 = sin límite; el HTTP aplica su default).
func (s *Service) ListUnacked(limit int) ([]store.InboxMsg, error) {
	return s.st.InboxListUnacked(limit)
}

// Ack marca el mensaje como atendido y lo regresa ya ackeado. Idempotente:
// si ya estaba ackeado lo devuelve igual. ErrNotFound si no existe.
func (s *Service) Ack(id string) (*store.InboxMsg, error) {
	ok, err := s.st.InboxAck(id)
	if err != nil {
		return nil, err
	}
	if ok {
		s.log.Info("ack", "kind", "inbox", "id", id)
	}
	m, err := s.st.InboxGet(id)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Wait regresa los mensajes sin ack disponibles. Si no hay ninguno, espera
// hasta timeout (recortado a MaxWait) o hasta que Add inserte uno nuevo
// (broadcast por canal, sin reintentos ni polling) y vuelve a listar: el
// long-poll de la fase 2. Nunca regresa error; si la base falla, regresa lo
// que pueda (lista vacía y error). El long-poll de la fase 2.
func (s *Service) Wait(ctx context.Context, timeout time.Duration) ([]store.InboxMsg, error) {
	timeout = min(max(timeout, 0), MaxWait)
	s.listenMu.Lock()
	listen := s.listen
	s.listenMu.Unlock()
	if listen != nil && timeout > 0 {
		listen(timeout) // el poller sale de su siesta: sin esto, on-demand añade hasta ~30 s
	}
	ch := s.subscribe()
	defer s.unsubscribe(ch)
	if msgs, err := s.ListUnacked(defaultListLimit); err != nil {
		return nil, err
	} else if len(msgs) > 0 {
		return msgs, nil
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
	case <-ctx.Done():
	}
	return s.ListUnacked(defaultListLimit)
}

// subscribe registra un canal de despertar para este Wait.
func (s *Service) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.wakeers = append(s.wakeers, ch)
	s.mu.Unlock()
	return ch
}

func (s *Service) unsubscribe(ch chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, w := range s.wakeers {
		if w == ch {
			s.wakeers = append(s.wakeers[:i], s.wakeers[i+1:]...)
			break
		}
	}
}

// wake despierta a todos los Wait. Los canales son buffered de 1: Add nunca
// bloquea aunque nadie espere.
func (s *Service) wake() {
	s.mu.Lock()
	ws := append([]chan struct{}(nil), s.wakeers...)
	s.mu.Unlock()
	for _, ch := range ws {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Qualifies decide si un mensaje entra al inbox (regla congelada del plan):
// texto no vacío Y (empieza con el comando /t, o es reply a un mensaje del
// propio bot). El username del bot solo importa para /t@<bot>; si botID o
// botUsername llegan vacíos (GetMe falló al arrancar), el reply no califica y
// solo las formas de /t sin sufijo funcionan.
func Qualifies(m telegram.Message, botID int64, botUsername string) bool {
	if strings.TrimSpace(m.Text) == "" {
		return false
	}
	if isTCommand(m.Text, botUsername) {
		return true
	}
	return botID != 0 && m.ReplyToMessage != nil &&
		m.ReplyToMessage.From != nil && m.ReplyToMessage.From.ID == botID
}

// isTCommand reconoce el comando /t: "/t" solo, "/t texto…" o
// "/t@<botUsername> texto…" (el sufijo del comando se compara sin distinguir
// mayúsculas, como hace Telegram). Debe ser el comando completo: "/task" u
// otros comandos que empiecen con "t" no califican.
func isTCommand(text, botUsername string) bool {
	lower := strings.ToLower(text)
	if lower == "/t" || strings.HasPrefix(lower, "/t ") {
		return true
	}
	if botUsername == "" {
		return false
	}
	prefix := "/t@" + strings.ToLower(botUsername)
	return lower == prefix || strings.HasPrefix(lower, prefix+" ")
}
