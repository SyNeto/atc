// Router del canal abierto: decide qué hacer con cada update del poller
// según las reglas congeladas del plan (docs/plans/inbox-delegacion.md):
//
//  1. texto que empieza con /t (o /t@<bot>) → inbox SIEMPRE, aunque sea
//     reply a una pregunta pendiente.
//  2. reply a un mensaje del propio bot → primero ask.TryHandleMessage (una
//     pregunta pendiente de texto libre); si no respondió nada → inbox.
//  3. cualquier otro update → el flujo de siempre (ask.HandleUpdate).
//
// Vive en este paquete (no en cmd/atc) para que httpapi y mcpserver puedan
// reutilizarlo en la fase 2 sin depender de package main: solo pide del
// servicio de preguntas la interfaz Asks.
package inbox

import (
	"context"
	"log/slog"
	"strconv"

	"atc/internal/store"
	"atc/internal/telegram"
)

// Asks es lo que el router necesita del servicio de preguntas.
type Asks interface {
	// HandleUpdate es el procesamiento de siempre (bookkeeping de
	// chats/usuarios vistos, respuestas a preguntas, callbacks).
	HandleUpdate(ctx context.Context, u telegram.Update)
	// TryHandleMessage responde un reply a una pregunta pendiente y regresa
	// si efectivamente respondió.
	TryHandleMessage(ctx context.Context, m *telegram.Message) bool
	// SeeMessage registra el chat y el usuario de un mensaje (bookkeeping que
	// HandleUpdate hace por su cuenta; el router lo necesita aparte para las
	// reglas 1 y 2, que no pasan por HandleUpdate).
	SeeMessage(m *telegram.Message)
}

type Router struct {
	asks  Asks
	svc   *Service
	botID int64
	botU  string
	log   *slog.Logger
}

// NewRouter arma el router. botID y botUsername vienen de GetMe al arrancar;
// si son 0/"" (GetMe falló), solo la regla 1 (/t sin sufijo) llena el inbox.
func NewRouter(asks Asks, svc *Service, botID int64, botUsername string, log *slog.Logger) *Router {
	if log == nil {
		log = slog.Default()
	}
	return &Router{asks: asks, svc: svc, botID: botID, botU: botUsername, log: log}
}

// HandleUpdate enruta un update (es el handle que el poller llama por cada uno).
func (r *Router) HandleUpdate(ctx context.Context, u telegram.Update) {
	m := u.Message
	if m == nil {
		// Callbacks, mensajes editados, posts de canal y my_chat_member: el
		// flujo de siempre (el inbox solo captura mensajes nuevos).
		r.asks.HandleUpdate(ctx, u)
		return
	}
	r.asks.SeeMessage(m)
	switch {
	case isTCommand(m.Text, r.botU):
		// Regla 1: /t va al inbox siempre, aunque responda a una pregunta.
		r.add(ctx, m)
	case Qualifies(*m, r.botID, r.botU):
		// Regla 2: reply al propio bot; primero la pregunta pendiente.
		if r.asks.TryHandleMessage(ctx, m) {
			return
		}
		r.add(ctx, m)
	default:
		// Regla 3: todo lo demás va al flujo de siempre (ask lo ignora si no
		// es una respuesta que le importe).
		r.asks.HandleUpdate(ctx, u)
	}
}

// add guarda el mensaje en el inbox con el texto completo tal cual.
func (r *Router) add(ctx context.Context, m *telegram.Message) {
	if m.Chat == nil || m.From == nil {
		r.log.Warn("inbox: mensaje sin chat o sin remitente; ignorado", "message_id", m.MessageID)
		return
	}
	var replyTo int
	if m.ReplyToMessage != nil {
		replyTo = m.ReplyToMessage.MessageID
	}
	if _, err := r.svc.Add(ctx, store.InboxMsg{
		ChatID:           strconv.FormatInt(m.Chat.ID, 10),
		ThreadID:         m.MessageThreadID,
		UserID:           m.From.ID,
		UserName:         m.From.DisplayName(),
		Text:             m.Text,
		ReplyToMessageID: replyTo,
	}); err != nil {
		r.log.Error("inbox: no se pudo guardar el mensaje", "message_id", m.MessageID, "error", err.Error())
	}
}
