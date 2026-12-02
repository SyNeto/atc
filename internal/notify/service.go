package notify

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"agent-notify/internal/store"
	"agent-notify/internal/telegram"
)

// Sender es lo que Service necesita de Telegram (permite mocks en tests).
type Sender interface {
	SendMessage(ctx context.Context, p telegram.SendParams) (int, error)
	CreateForumTopic(ctx context.Context, chatID, name string) (int, error)
}

// ErrNotConfigured: falta TELEGRAM_CHAT_ID (modo configuración).
var ErrNotConfigured = errors.New("falta TELEGRAM_CHAT_ID: obtén el chat_id con 'agent-notify whoami' y reinicia")

type Result struct {
	MessageID int `json:"message_id"`
	ThreadID  int `json:"thread_id,omitempty"`
}

type Service struct {
	tg     Sender
	topics *store.Store
	chatID string
	log    *slog.Logger
	// topicMu serializa la resolución/creación de temas para no crear duplicados
	// cuando llegan dos mensajes nuevos al mismo tema a la vez. Es raro y barato.
	topicMu sync.Mutex
}

func NewService(tg Sender, topics *store.Store, chatID string, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{tg: tg, topics: topics, chatID: chatID, log: log}
}

// isGeneral: el tema General no lleva message_thread_id (mandar 1 falla).
func isGeneral(topic string) bool {
	return topic == "" || strings.EqualFold(topic, "general")
}

// Notify valida, formatea y envía. source es "http" o "mcp" (solo para logs).
// Es la única puerta de salida hacia Telegram y regresa el message_id, para que
// una futura interacción bidireccional pueda correlacionar respuestas.
func (s *Service) Notify(ctx context.Context, source string, r Request) (res Result, err error) {
	defer func() {
		attrs := []any{
			"source", source, "status", r.Status, "agent", r.Agent,
			"project", r.Project, "topic", r.Topic, "ok", err == nil,
		}
		if err != nil {
			s.log.Error("notify", append(attrs, "error", err.Error())...)
		} else {
			s.log.Info("notify", append(attrs, "message_id", res.MessageID)...)
		}
	}()

	if err = r.Normalize(); err != nil {
		return res, err
	}
	params := telegram.SendParams{
		ChatID:              s.chatID,
		Text:                Format(r),
		ParseMode:           "HTML",
		DisableNotification: r.Silent,
	}

	res.MessageID, res.ThreadID, err = s.Send(ctx, r.Topic, params)
	return res, err
}

// Send publica params en el tema indicado ("" o "General" = sin thread): resuelve
// o crea el tema y, si Telegram dice "thread not found", lo recrea y reintenta
// una vez. Lo usan Notify y las preguntas.
func (s *Service) Send(ctx context.Context, topic string, params telegram.SendParams) (msgID, threadID int, err error) {
	if s.chatID == "" {
		return 0, 0, ErrNotConfigured
	}
	params.ChatID = s.chatID
	if isGeneral(topic) {
		params.MessageThreadID = 0
		msgID, err = s.tg.SendMessage(ctx, params)
		return msgID, 0, err
	}
	threadID, err = s.resolveTopic(ctx, topic)
	if err != nil {
		return 0, 0, err
	}
	params.MessageThreadID = threadID
	msgID, err = s.tg.SendMessage(ctx, params)
	if telegram.IsThreadNotFound(err) {
		s.log.Warn("topic: thread ya no existe, recreando", "topic", topic, "thread_id", threadID)
		threadID, err = s.recreateTopic(ctx, topic, threadID)
		if err != nil {
			return 0, 0, err
		}
		params.MessageThreadID = threadID
		msgID, err = s.tg.SendMessage(ctx, params)
	}
	return msgID, threadID, err
}

// ChatID es el chat configurado.
func (s *Service) ChatID() string { return s.chatID }

func (s *Service) resolveTopic(ctx context.Context, topic string) (int, error) {
	s.topicMu.Lock()
	defer s.topicMu.Unlock()
	if id, ok := s.topics.Get(topic); ok {
		return id, nil
	}
	return s.createLocked(ctx, topic)
}

func (s *Service) recreateTopic(ctx context.Context, topic string, stale int) (int, error) {
	s.topicMu.Lock()
	defer s.topicMu.Unlock()
	// Otro request pudo haberlo recreado ya.
	if id, ok := s.topics.Get(topic); ok && id != stale {
		return id, nil
	}
	if err := s.topics.DeleteIf(topic, stale); err != nil {
		return 0, err
	}
	return s.createLocked(ctx, topic)
}

func (s *Service) createLocked(ctx context.Context, topic string) (int, error) {
	id, err := s.tg.CreateForumTopic(ctx, s.chatID, topic)
	if err != nil {
		return 0, err
	}
	s.log.Info("topic creado", "topic", topic, "thread_id", id)
	if err := s.topics.Set(topic, id); err != nil {
		// El tema existe en Telegram; el mensaje sí puede salir. Solo avisamos.
		s.log.Error("topic: no se pudo persistir", "topic", topic, "error", err.Error())
	}
	return id, nil
}
