package inbox_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"atc/internal/inbox"
	"atc/internal/store"
	"atc/internal/telegram"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	botID   = int64(987654)
	botUser = "mock_bot"
	me      = int64(730000001)
)

func setup(t *testing.T) (*store.Store, *inbox.Service) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, inbox.NewService(st, quiet)
}

func msg(text string) store.InboxMsg {
	return store.InboxMsg{ChatID: "-1001", UserID: me, UserName: "Ana", Text: text}
}

func TestQualifies(t *testing.T) {
	replyFromBot := telegram.Message{Text: "ya lo vi", ReplyToMessage: &telegram.Message{
		MessageID: 555, From: &telegram.User{ID: botID, IsBot: true}}}
	replyFromHuman := telegram.Message{Text: "hola", ReplyToMessage: &telegram.Message{
		MessageID: 556, From: &telegram.User{ID: me}}}
	replyNoFrom := telegram.Message{Text: "hola", ReplyToMessage: &telegram.Message{MessageID: 557}}
	replySinTexto := telegram.Message{ReplyToMessage: &telegram.Message{
		MessageID: 558, From: &telegram.User{ID: botID, IsBot: true}}}

	cases := []struct {
		name  string
		m     telegram.Message
		botID int64
		botU  string
		want  bool
	}{
		{"comando solo", telegram.Message{Text: "/t"}, botID, botUser, true},
		{"comando con texto", telegram.Message{Text: "/t corre los tests"}, botID, botUser, true},
		{"comando con bot", telegram.Message{Text: "/t@" + botUser + " corre"}, botID, botUser, true},
		{"comando con bot solo", telegram.Message{Text: "/t@" + botUser}, botID, botUser, true},
		{"comando mayúsculas", telegram.Message{Text: "/T@Mock_Bot corre"}, botID, botUser, true},
		{"otro comando t", telegram.Message{Text: "/task corre"}, botID, botUser, false},
		{"t pegado", telegram.Message{Text: "/tcorre"}, botID, botUser, false},
		{"bot equivocado", telegram.Message{Text: "/t@otro_bot corre"}, botID, botUser, false},
		{"sin bot, comando con bot", telegram.Message{Text: "/t@" + botUser}, 0, "", false},
		{"sin bot, comando solo", telegram.Message{Text: "/t corre"}, 0, "", true},
		{"reply al bot", replyFromBot, botID, botUser, true},
		{"reply sin texto", replySinTexto, botID, botUser, false},
		{"reply a un humano", replyFromHuman, botID, botUser, false},
		{"reply sin from", replyNoFrom, botID, botUser, false},
		{"reply al bot sin GetMe", replyFromBot, 0, "", false},
		{"texto vacío", telegram.Message{}, botID, botUser, false},
		{"solo espacios", telegram.Message{Text: "   "}, botID, botUser, false},
	}
	for _, c := range cases {
		if got := inbox.Qualifies(c.m, c.botID, c.botU); got != c.want {
			t.Errorf("%s: Qualifies = %v, quiero %v", c.name, got, c.want)
		}
	}
}

func TestAddListAck(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()

	// El texto se guarda tal cual (decisión congelada: no se limpia el comando).
	m, err := svc.Add(ctx, msg("/t  despliega  con espacios "))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID == "" || m.CreatedAt.IsZero() {
		t.Fatalf("Add debe asignar id y created_at: %+v", m)
	}
	ms, err := svc.ListUnacked(10)
	if err != nil || len(ms) != 1 {
		t.Fatalf("list: %+v %v", ms, err)
	}
	if ms[0].Text != "/t  despliega  con espacios " {
		t.Errorf("text = %q, quiero el texto completo tal cual", ms[0].Text)
	}

	ok, err := svc.Ack(m.ID)
	if err != nil || ok == nil || ok.AckedAt.IsZero() {
		t.Fatalf("ack: %+v %v", ok, err)
	}
	if m2, err := svc.Ack(m.ID); err != nil || m2 == nil || m2.AckedAt.IsZero() {
		t.Fatalf("re-ack debe ser idempotente (devuelve el msg ackeado): %+v %v", m2, err)
	}
	if ms, _ = svc.ListUnacked(10); len(ms) != 0 {
		t.Fatalf("tras ack deben desaparecer de la lista: %+v", ms)
	}
	if _, err := svc.Ack("no-existe"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ack de inexistente debe dar ErrNotFound: %v", err)
	}
}

// Wait despierta cuando Add inserta un mensaje nuevo.
func TestWaitWakesOnAdd(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()

	done := make(chan []store.InboxMsg, 1)
	go func() { ms, _ := svc.Wait(ctx, 5*time.Second); done <- ms }()
	time.Sleep(50 * time.Millisecond) // deja a Wait llegar al select
	if _, err := svc.Add(ctx, msg("corre los tests")); err != nil {
		t.Fatal(err)
	}
	select {
	case ms := <-done:
		if len(ms) != 1 || ms[0].Text != "corre los tests" {
			t.Fatalf("Wait regresó %+v, quiero el mensaje nuevo", ms)
		}
	case <-time.After(time.Second):
		t.Fatal("Wait no despertó con el Add")
	}
}

// Con mensajes ya guardados, Wait regresa de inmediato sin esperar el timeout;
// con el inbox vacío espera el timeout completo y regresa lo que haya (nada).
func TestWaitTimeout(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	if _, err := svc.Add(ctx, msg("uno")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Add(ctx, msg("dos")); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ms, err := svc.Wait(ctx, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || time.Since(start) > time.Second {
		t.Fatalf("con mensajes debe regresar de inmediato: %+v (%s)", ms, time.Since(start))
	}

	// Sin mensajes sin ack (ya los ackeamos arriba) espera el timeout completo
	// y regresa lo que haya: nada.
	for _, m := range ms {
		if _, err := svc.Ack(m.ID); err != nil {
			t.Fatal(err)
		}
	}
	start = time.Now()
	if ms, _ = svc.Wait(ctx, 30*time.Millisecond); len(ms) != 0 {
		t.Fatalf("vacío: %+v", ms)
	}
	if time.Since(start) < 25*time.Millisecond {
		t.Errorf("debió esperar el timeout, tardó %s", time.Since(start))
	}
}

// Varios Wait a la vez se despiertan todos con el mismo Add.
func TestWaitBroadcast(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	const n = 3
	done := make(chan []store.InboxMsg, n)
	for i := 0; i < n; i++ {
		go func() { ms, _ := svc.Wait(ctx, 5*time.Second); done <- ms }()
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := svc.Add(ctx, msg("broadcast")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		select {
		case ms := <-done:
			if len(ms) != 1 || ms[0].Text != "broadcast" {
				t.Fatalf("espera %d: %+v", i, ms)
			}
		case <-time.After(time.Second):
			t.Fatalf("espera %d: no despertó", i)
		}
	}
}

// Wait pide al poller que escuche durante su timeout (vía SetListen): sin
// esto, POLL_MODE on-demand añadiría hasta ~30 s de latencia al canal abierto.
func TestWaitLlamaListen(t *testing.T) {
	st, svc := setup(t)
	defer st.Close()
	var got atomic.Value
	svc.SetListen(func(d time.Duration) { got.Store(d) })
	ctx := context.Background()
	svc.Wait(ctx, 3*time.Second)
	d, ok := got.Load().(time.Duration)
	if !ok || d != 3*time.Second {
		t.Fatalf("listen = %v, quiero 3s", got.Load())
	}
}
