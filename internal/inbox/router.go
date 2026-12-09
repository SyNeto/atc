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
	"strings"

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

// Router enruta updates del poller entre ask y el inbox.
type Router struct {
	asks  Asks
	svc   *Service
	botID int64
	botU  string
	log   *slog.Logger

	// rx es el reactor opcional (feedback de captura en el chat). Lo pone
	// main con el client real; sin reactor el router funciona igual.
	rx Reactor
}

// Reactor pone una reacción en un mensaje (setMessageReaction del client).
type Reactor interface {
	React(ctx context.Context, chatID string, messageID int, emoji string) error
}

// Emojis de feedback. Telegram solo acepta su set de reacciones (📥/✅ no son
// válidos), así que usamos del set permitido.
const (
	reactAnswer = "👏" // el reply quedó registrado como respuesta a una pregunta
	reactInbox  = "👍" // el reply se mandó al inbox como orden
)

// SetReactor conecta el feedback de captura (main lo llama con el client).
func (r *Router) SetReactor(rx Reactor) { r.rx = rx }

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
		// Un reply que es SOLO etiquetas (@a @b) no es respuesta ni orden:
		// se descarta con audit (el usuario estaba etiquetando a alguien).
		if onlyMentions(m.Text) {
			r.svc.DiscardAudited(m, "solo_menciones")
			return
		}
		if r.asks.TryHandleMessage(ctx, m) {
			return // el react 👏 lo dispara ask vía OnAnswer
		}
		r.add(ctx, m)
		r.react(ctx, m, reactInbox)
	default:
		// Regla 3: todo lo demás va al flujo de siempre (ask lo ignora si no
		// es una respuesta que le importe). Con un matiz nuevo: una etiqueta
		// pura (@a @b) como reply tampoco se ofrece a ask como respuesta —
		// Telegram a veces no trae el from del mensaje respondido (mensajes
		// viejos), así que aquí el reply a la pregunta del bot NO califica
		// por Qualifies y sin este guard el ask se la comería igual.
		if m.ReplyToMessage != nil && onlyMentions(m.Text) &&
			(m.ReplyToMessage.From == nil || m.ReplyToMessage.From.ID == r.botID) {
			r.svc.DiscardAudited(m, "solo_menciones")
			return
		}
		r.asks.HandleUpdate(ctx, u)
	}
}

// ReactAnswer es el hook que el servicio ask invoca (OnAnswer) cuando un
// reply del usuario quedó registrado como respuesta: reacciona 👏 como
// feedback de captura.
func (r *Router) ReactAnswer(ctx context.Context, m *telegram.Message) {
	r.react(ctx, m, reactAnswer)
}

// react deja una reacción en el mensaje del usuario como feedback de captura.
// Es cosmético: sin reactor o en un chat sin reacciones, solo queda el log.
func (r *Router) react(ctx context.Context, m *telegram.Message, emoji string) {
	if r.rx == nil || m.Chat == nil || m.From == nil {
		return
	}
	chatID := strconv.FormatInt(m.Chat.ID, 10)
	if err := r.rx.React(ctx, chatID, m.MessageID, emoji); err != nil {
		r.log.Warn("inbox: la reacción de feedback falló", "msg", m.MessageID,
			"emoji", emoji, "error", err.Error())
	}
}

// onlyMentions regresa true si el texto es SOLO etiquetas (@usuario separadas
// por espacios, comas o saltos, con adornos opcionales): el usuario estaba
// etiquetando a alguien, no hablándole al bot. Los tokens sin ninguna letra
// ni dígito (emoji, puntuación suelta) cuentan como adornos y se ignoran.
// Un reply con cualquier otra palabra ("@a revisa esto") NO es solo-mentions.
func onlyMentions(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	toks := strings.FieldsFunc(t, func(rn rune) bool {
		return rn == ' ' || rn == '\t' || rn == '\n' || rn == ',' || rn == ';'
	})
	if len(toks) == 0 {
		return false
	}
	for _, tok := range toks {
		if !hasWordRune(tok) {
			continue // adorno: emoji o puntuación suelta
		}
		if !mentionToken(tok) {
			return false
		}
	}
	return true
}

// hasWordRune dice si el token tiene al menos una letra, dígito o @_.
func hasWordRune(tok string) bool {
	for _, rn := range tok {
		if rn == '@' || rn == '_' || (rn >= '0' && rn <= '9') ||
			(rn >= 'a' && rn <= 'z') || (rn >= 'A' && rn <= 'Z') {
			return true
		}
	}
	return false
}

// mentionToken valida una etiqueta: "@", core de 4+ caracteres [A-Za-z0-9_]
// (el username de Telegram), y lo que siga debe ser solo puntuación o emoji
// de cierre (que se recorta).
func mentionToken(tok string) bool {
	if !strings.HasPrefix(tok, "@") {
		return false
	}
	rs := []rune(tok[1:])
	isWord := func(rn rune) bool {
		return rn == '_' || (rn >= '0' && rn <= '9') ||
			(rn >= 'a' && rn <= 'z') || (rn >= 'A' && rn <= 'Z')
	}
	for len(rs) > 0 && !isWord(rs[len(rs)-1]) {
		rs = rs[:len(rs)-1]
	}
	if len(rs) < 4 {
		return false
	}
	for _, rn := range rs {
		if !isWord(rn) {
			return false
		}
	}
	return true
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
