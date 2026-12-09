package inbox_test

import (
	"context"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"atc/internal/ask"
	"atc/internal/inbox"
	"atc/internal/notify"
	"atc/internal/store"
	"atc/internal/telegram"
	"atc/internal/telegram/telegramtest"
)

// El router se prueba con el stack real (ask + notify sobre el mock de la Bot
// API vía TELEGRAM_API_BASE) para validar las reglas de ruteo de punta a punta.
const chatIDRT = "-1001234567890"

func setupRouter(t *testing.T, botID int64, botUser string) (*store.Store, *ask.Service, *inbox.Service, *inbox.Router) {
	t.Helper()
	f := telegramtest.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	tg := telegram.New(f.URL, telegramtest.Token, quiet,
		telegram.WithSleep(func(context.Context, time.Duration) error { return nil }))
	svc := notify.NewService(tg, st, chatIDRT, quiet)
	asks := ask.New(tg, svc, st, ask.Config{Allowed: map[int64]bool{me: true}}, quiet)
	ib := inbox.NewService(st, quiet)
	rt := inbox.NewRouter(asks, ib, botID, botUser, quiet)
	rx := &reactRecorder{}
	rt.SetReactor(rx)
	asks.OnAnswer = rt.ReactAnswer
	lastReact = rx
	return st, asks, ib, rt
}

// lastReact guarda el reactRecorder del último setupRouter: los tests de este
// archivo corren en serie, sin t.Parallel.
var lastReact *reactRecorder

func reactOf(*inbox.Router) *reactRecorder { return lastReact }

// reactRecorder graba las reacciones de feedback del router.
type reactRecorder struct {
	mu  sync.Mutex
	got []string // "<messageID>:<emoji>"
}

func (r *reactRecorder) React(_ context.Context, _ string, messageID int, emoji string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, strconv.Itoa(messageID)+":"+emoji)
	return nil
}

func (r *reactRecorder) has(msg int, emoji string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	want := strconv.Itoa(msg) + ":" + emoji
	for _, s := range r.got {
		if s == want {
			return true
		}
	}
	return false
}

// botReplyUpdate arma un reply: toBot indica si el mensaje al que se responde
// fue mandado por el propio bot.
func botReplyUpdate(to int, toBot bool, text string) telegram.Update {
	from := &telegram.User{ID: botID, IsBot: true, FirstName: "Bot"}
	if !toBot {
		from = &telegram.User{ID: me, FirstName: "Ana"}
	}
	return telegram.Update{Message: &telegram.Message{
		MessageID: 999, Text: text, From: &telegram.User{ID: me, FirstName: "Ana"},
		Chat:           &telegram.Chat{ID: -1001234567890, Title: "Mi Lab", Type: "supergroup"},
		ReplyToMessage: &telegram.Message{MessageID: to, From: from},
	}}
}

// replyNoFrom arma un reply cuyo reply_to_message NO trae from: Telegram
// omite el remitente del mensaje citado en mensajes viejos (> 24 h) — así se
// perdió el caso woo-docs (el router no puede ver que respondía al bot).
func replyNoFrom(to int, text string) telegram.Update {
	return telegram.Update{Message: &telegram.Message{
		MessageID: 999, Text: text, From: &telegram.User{ID: me, FirstName: "Ana"},
		Chat:           &telegram.Chat{ID: -1001234567890, Title: "Mi Lab", Type: "supergroup"},
		ReplyToMessage: &telegram.Message{MessageID: to},
	}}
}

func plainUpdate(text string) telegram.Update {
	return telegram.Update{Message: &telegram.Message{
		MessageID: 998, Text: text, From: &telegram.User{ID: me, FirstName: "Ana"},
		Chat: &telegram.Chat{ID: -1001234567890, Title: "Mi Lab", Type: "supergroup"},
	}}
}

func unacked(t *testing.T, ib *inbox.Service) []store.InboxMsg {
	t.Helper()
	ms, err := ib.ListUnacked(100)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// Regla 1: /t va al inbox siempre — incluso siendo reply a una pregunta
// pendiente (no la responde) — y el texto se guarda tal cual.
func TestRouterTCommandGoesToInboxAlways(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	// Una pregunta pendiente de texto libre, para intentar "robarla".
	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Despliego?"})
	if err != nil {
		t.Fatal(err)
	}

	rt.HandleUpdate(ctx, plainUpdate("/t corre los tests"))
	ms := unacked(t, ib)
	if len(ms) != 1 || ms[0].Text != "/t corre los tests" {
		t.Fatalf("inbox = %+v, quiero el /t tal cual", ms)
	}
	if ms[0].ChatID != chatIDRT || ms[0].UserID != me || ms[0].UserName != "Ana" {
		t.Errorf("remite: %+v", ms[0])
	}
	// Y siendo reply a la pregunta (mensaje del bot), la regla 1 manda: va al
	// inbox y no la responde.
	rt.HandleUpdate(ctx, botReplyUpdate(q.MessageID, true, "/t hazlo"))
	ms = unacked(t, ib)
	if len(ms) != 2 {
		t.Fatalf("inbox = %d mensajes, quiero 2", len(ms))
	}
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusPending {
		t.Errorf("la pregunta quedó %s, quiero pending: el /t no responde", got.Status)
	}
}

// Regla 2: reply al propio bot que responde una pregunta pendiente → ask la
// responde y NO entra al inbox.
func TestRouterReplyAnswersQuestion(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Corres los tests?"})
	if err != nil {
		t.Fatal(err)
	}

	rt.HandleUpdate(ctx, botReplyUpdate(q.MessageID, true, "sí, en verde"))
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("el inbox debe quedar vacío: %+v", ms)
	}
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusAnswered || got.AnswerText != "sí, en verde" {
		t.Errorf("pregunta: %+v", got)
	}
}

// Regla 2, filtro de etiquetas: un reply que es SOLO menciones (@a @b) no es
// respuesta ni orden: no consume la pregunta pendiente, no va al inbox y deja
// audit de descarte.
func TestRouterOnlyMentionsDiscarded(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Qué dominio falta?"})
	if err != nil {
		t.Fatal(err)
	}

	for _, txt := range []string{"@fulano", "@fulano @betope", "@Fulano. 🙏", "@ana1, @beto2\t@c3d4", "@fulano 👏"} {
		rt.HandleUpdate(ctx, botReplyUpdate(q.MessageID, true, txt))
	}
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("solo-@ no debe capturar al inbox: %+v", ms)
	}
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusPending {
		t.Errorf("solo-@ no debe responder la pregunta; quedó %s", got.Status)
	}
}

// El mismo filtro NO atrapa texto con contenido: "@fulano revisa esto" es una
// respuesta de texto real para la pregunta (o orden, si no es pregunta).
func TestRouterMentionWithContentStillAnswers(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Corres los tests?"})
	if err != nil {
		t.Fatal(err)
	}

	rt.HandleUpdate(ctx, botReplyUpdate(q.MessageID, true, "@fulano revisa esto"))
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("el inbox debe quedar vacío: %+v", ms)
	}
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusAnswered || got.AnswerText != "@fulano revisa esto" {
		t.Errorf("pregunta: %+v", got)
	}
}

// Feedback de captura: consumir como respuesta reacciona 👏; mandar al inbox,
// 👍. Sin reactor el router sigue funcionando (se cubre con el nil default en
// otros tests de este archivo que no lo ponen… este archivo siempre lo pone,
// así que aquí se valida el emoji y el message id).
func TestRouterReactionsOnCapture(t *testing.T) {
	ctx := context.Background()
	_, asks, ib, rt := setupRouter(t, botID, botUser)
	rx := reactOf(rt)

	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Corres los tests?"})
	if err != nil {
		t.Fatal(err)
	}

	// 1) respuesta → 👏 sobre el mensaje del usuario
	rt.HandleUpdate(ctx, botReplyUpdate(q.MessageID, true, "sí"))
	if !rx.has(999, "👏") {
		t.Errorf("quiero reacción 👏 en el reply de respuesta; got=%v", rx.got)
	}

	// 2) no-pregunta → inbox + 👍 sobre el mensaje del usuario
	rt.HandleUpdate(ctx, botReplyUpdate(1, true, "Has un poc"))
	ms := unacked(t, ib)
	if len(ms) != 1 {
		t.Fatalf("inbox = %d, quiero 1", len(ms))
	}
	if !rx.has(999, "👍") {
		t.Errorf("quiero reacción 👍 en el reply a inbox; got=%v", rx.got)
	}
}

// Regla 3: el reply a la pregunta sin from en el reply_to (Telegram en
// mensajes viejos) no califica por Qualifies; el guard de etiquetas del
// default evita que ask se lo coma como respuesta.
func TestRouterRule3OnlyMentionsDiscarded(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Dominio nuevo?"})
	if err != nil {
		t.Fatal(err)
	}

	rt.HandleUpdate(ctx, replyNoFrom(q.MessageID, "@fulano @betope"))
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("solo-@ no debe capturar al inbox: %+v", ms)
	}
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusPending {
		t.Errorf("solo-@ no debe responder la pregunta; quedó %s", got.Status)
	}
	if rx := reactOf(rt); rx.has(999, "👏") || rx.has(999, "👍") {
		t.Errorf("el descarte no debe reaccionar: %v", rx.got)
	}
}

// Regla 3 con contenido: el reply sin from a la pregunta SÍ la responde
// (flujo de siempre) y dispara el react 👏 vía el hook OnAnswer.
func TestRouterRule3MentionContentAnswers(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Dominio nuevo?"})
	if err != nil {
		t.Fatal(err)
	}

	rt.HandleUpdate(ctx, replyNoFrom(q.MessageID, "@fulano revisa esto"))
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("el inbox debe quedar vacío: %+v", ms)
	}
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusAnswered || got.AnswerText != "@fulano revisa esto" {
		t.Errorf("pregunta: %+v", got)
	}
	if !reactOf(rt).has(999, "👏") {
		t.Errorf("quiero react 👏 vía OnAnswer")
	}
}

// Regla 2 (resto): reply al propio bot que NO es una pregunta → inbox.
func TestRouterReplyToBotNoQuestionGoesToInbox(t *testing.T) {
	ctx := context.Background()
	_, _, ib, rt := setupRouter(t, botID, botUser)

	// El mensaje 555 del bot no corresponde a ninguna pregunta.
	rt.HandleUpdate(ctx, botReplyUpdate(555, true, "ya lo vi"))
	ms := unacked(t, ib)
	if len(ms) != 1 || ms[0].Text != "ya lo vi" || ms[0].ReplyToMessageID != 555 {
		t.Fatalf("inbox = %+v, quiero el reply", ms)
	}
}

// Regla 3: cualquier otro mensaje va al flujo de siempre y no llena el inbox;
// los callbacks siguen llegando a ask.
func TestRouterRestFlowsToAsk(t *testing.T) {
	ctx := context.Background()
	st, asks, ib, rt := setupRouter(t, botID, botUser)

	// Mensaje ajeno: ask lo ignora, el inbox no lo captura.
	rt.HandleUpdate(ctx, plainUpdate("ruido de grupo"))
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("el inbox no debe capturar ruido: %+v", ms)
	}

	// Un callback (clic en la opción 0 de una pregunta) pasa por ask.
	q, err := asks.Ask(ctx, "test", ask.Request{Question: "¿Despliego?", Options: []string{"Sí", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	rt.HandleUpdate(ctx, telegram.Update{CallbackQuery: &telegram.CallbackQuery{
		ID: "cb1", From: telegram.User{ID: me, FirstName: "Ana"}, Data: "q:" + q.ID + ":0",
		Message: &telegram.Message{MessageID: q.MessageID, Chat: &telegram.Chat{ID: -1001234567890}},
	}})
	got, err := st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusAnswered {
		t.Errorf("el callback debió responder la pregunta: %s", got.Status)
	}
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Errorf("el inbox no debe capturar callbacks: %+v", ms)
	}
}

// Degradación: si GetMe falló (botID 0), el reply al bot no califica y solo
// /t (sin sufijo) llena el inbox.
func TestRouterWithoutGetMe(t *testing.T) {
	ctx := context.Background()
	_, _, ib, rt := setupRouter(t, 0, "")

	rt.HandleUpdate(ctx, botReplyUpdate(555, true, "ya lo vi"))
	if ms := unacked(t, ib); len(ms) != 0 {
		t.Fatalf("sin GetMe el reply no debe entrar: %+v", ms)
	}
	rt.HandleUpdate(ctx, plainUpdate("/t corre los tests"))
	ms := unacked(t, ib)
	if len(ms) != 1 || ms[0].Text != "/t corre los tests" {
		t.Fatalf("sin GetMe /t debe entrar: %+v", ms)
	}
	// /t@<bot> no puede verificarse sin username del bot.
	rt.HandleUpdate(ctx, plainUpdate("/t@mock_bot corre"))
	if ms = unacked(t, ib); len(ms) != 1 {
		t.Fatalf("sin GetMe /t@bot no debe entrar: %+v", ms)
	}
}

// El bookkeeping de chats/usuarios vistos no se pierde para las reglas 1 y 2.
func TestRouterKeepsSeenBookkeeping(t *testing.T) {
	ctx := context.Background()
	st, _, _, rt := setupRouter(t, botID, botUser)

	rt.HandleUpdate(ctx, plainUpdate("/t hola"))
	if _, _, err := st.Seen(); err != nil {
		t.Fatal(err)
	}
	chats, users, err := st.Seen()
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 1 || chats[0].ID != -1001234567890 {
		t.Errorf("chats vistos: %+v", chats)
	}
	if len(users) != 1 || users[0].ID != me {
		t.Errorf("usuarios vistos: %+v", users)
	}
}
