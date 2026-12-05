package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"atc/internal/ask"
	"atc/internal/httpapi"
	"atc/internal/notify"
	"atc/internal/store"
	"atc/internal/telegram"
	"atc/internal/telegram/telegramtest"
)

// fakeInbox implementa la interfaz que httpapi y mcpserver esperan del service
// de inbox (el real llega con T-A en internal/inbox).
type fakeInbox struct {
	mu   sync.Mutex
	next int
	msgs []store.InboxMsg
	wake chan struct{}
}

func newFakeInbox() *fakeInbox { return &fakeInbox{wake: make(chan struct{}, 1)} }

func (f *fakeInbox) push(m store.InboxMsg) {
	f.mu.Lock()
	f.next++
	if m.ID == "" {
		m.ID = fmt.Sprintf("m%d", f.next)
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	f.msgs = append(f.msgs, m)
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *fakeInbox) unacked() []store.InboxMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []store.InboxMsg{}
	for _, m := range f.msgs {
		if m.AckedAt.IsZero() {
			out = append(out, m)
		}
	}
	return out
}

func (f *fakeInbox) ListUnacked(limit int) ([]store.InboxMsg, error) {
	out := f.unacked()
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeInbox) Ack(id string) (*store.InboxMsg, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.msgs {
		if f.msgs[i].ID == id {
			f.msgs[i].AckedAt = time.Now().UTC()
			return &f.msgs[i], nil
		}
	}
	return nil, store.ErrNotFound
}

func (f *fakeInbox) Wait(ctx context.Context, timeout time.Duration) ([]store.InboxMsg, error) {
	deadline := time.After(timeout)
	for {
		if out := f.unacked(); len(out) > 0 {
			return out, nil
		}
		select {
		case <-f.wake:
		case <-deadline:
			return f.unacked(), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func TestInboxAuth401(t *testing.T) {
	srv, _ := setup(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/inbox"},
		{http.MethodPost, "/inbox/abc/ack"},
	} {
		for _, auth := range []string{"", "Bearer nope", "Basic " + apiToken} {
			req, _ := http.NewRequest(c.method, srv.URL+c.path, nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 401 {
				t.Errorf("%s %s auth=%q → %d", c.method, c.path, auth, resp.StatusCode)
			}
		}
	}
}

func TestInboxListAndAck(t *testing.T) {
	srv, _, _, inb := setupFull(t)
	auth := "Bearer " + apiToken
	inb.push(store.InboxMsg{ID: "m1", UserID: 730026987, UserName: "SyNeto", Text: "corre los tests",
		ReplyToMessageID: 123, ThreadID: 0, CreatedAt: time.Date(2026, 12, 4, 23, 0, 0, 0, time.UTC)})
	acked := store.InboxMsg{ID: "m2", UserID: 730026987, UserName: "SyNeto", Text: "ya atendido"}
	inb.push(acked)
	if _, err := inb.Ack("m2"); err != nil {
		t.Fatal(err)
	}

	resp, m := get(t, srv.URL+"/inbox")
	msgs, _ := m["messages"].([]any)
	if resp.StatusCode != 200 || len(msgs) != 1 {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	v := msgs[0].(map[string]any)
	if v["id"] != "m1" || v["text"] != "corre los tests" || v["acked"] != false ||
		v["reply_to_message_id"] != float64(123) || v["thread_id"] != float64(0) {
		t.Fatalf("view=%v", v)
	}
	if from := v["from"].(map[string]any); from["id"] != float64(730026987) || from["name"] != "SyNeto" {
		t.Fatalf("from=%v", from)
	}
	if _, err := time.Parse(time.RFC3339, v["created_at"].(string)); err != nil {
		t.Fatalf("created_at no es RFC3339: %v", err)
	}

	// unacked=1 es redundante (default ya es solo sin ack) pero se acepta.
	if _, m = get(t, srv.URL+"/inbox?unacked=1"); len(m["messages"].([]any)) != 1 {
		t.Fatalf("unacked=1 → %v", m)
	}

	if resp, m = post(t, srv.URL+"/inbox/m1/ack", auth, ``); resp.StatusCode != 200 || m["acked"] != true || m["id"] != "m1" {
		t.Fatalf("ack: %d %v", resp.StatusCode, m)
	}
	if _, m = get(t, srv.URL+"/inbox"); len(m["messages"].([]any)) != 0 {
		t.Fatalf("tras ack quedan %v", m["messages"])
	}
	if resp, _ = post(t, srv.URL+"/inbox/nope/ack", auth, ``); resp.StatusCode != 404 {
		t.Fatalf("ack de id desconocido: %d", resp.StatusCode)
	}
}

func TestInboxWait(t *testing.T) {
	srv, _, _, inb := setupFull(t)

	// wait>0: el mensaje llega mientras el GET espera (long poll).
	go func() {
		time.Sleep(100 * time.Millisecond)
		inb.push(store.InboxMsg{ID: "w1", UserID: 730026987, UserName: "SyNeto", Text: "despierta"})
	}()
	resp, m := get(t, srv.URL+"/inbox?wait=5")
	if msgs := m["messages"].([]any); resp.StatusCode != 200 || len(msgs) != 1 {
		t.Fatalf("wait>0: %d %v", resp.StatusCode, m)
	}
	if _, m = post(t, srv.URL+"/inbox/w1/ack", "Bearer "+apiToken, ``); m["acked"] != true {
		t.Fatalf("ack: %v", m)
	}

	// wait=0 sin mensajes regresa enseguida y vacío (no se bloquea).
	start := time.Now()
	resp, m = get(t, srv.URL+"/inbox?wait=0")
	if resp.StatusCode != 200 || len(m["messages"].([]any)) != 0 || time.Since(start) > time.Second {
		t.Fatalf("wait=0: %d %v en %v", resp.StatusCode, m, time.Since(start))
	}

	for _, w := range []string{"abc", "-1"} {
		if resp, _ = get(t, srv.URL+"/inbox?wait="+w); resp.StatusCode != 400 {
			t.Fatalf("wait=%s → %d", w, resp.StatusCode)
		}
	}
}

func TestMCPInboxFlow(t *testing.T) {
	srv, _, _, inb := setupFull(t)
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{http.DefaultTransport}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	messages := func(sc map[string]any) []any {
		ms, _ := sc["messages"].([]any)
		return ms
	}

	// Vacío al principio: la tool regresa una lista, no error.
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "inbox", Arguments: map[string]any{}})
	if err != nil || res.IsError || len(messages(res.StructuredContent.(map[string]any))) != 0 {
		t.Fatalf("inbox vacío: res=%+v err=%v", res, err)
	}

	inb.push(store.InboxMsg{ID: "mc1", UserID: 730026987, UserName: "SyNeto", Text: "corre los tests"})
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "inbox", Arguments: map[string]any{"wait_seconds": 50, "unread_only": true}})
	if err != nil || res.IsError {
		t.Fatalf("inbox: res=%+v err=%v", res, err)
	}
	sc := res.StructuredContent.(map[string]any)
	if ms := messages(sc); len(ms) != 1 || ms[0].(map[string]any)["text"] != "corre los tests" {
		t.Fatalf("sc=%v", sc)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "ack_message", Arguments: map[string]any{"id": "mc1"}})
	if err != nil || res.IsError || res.StructuredContent.(map[string]any)["acked"] != true {
		t.Fatalf("ack_message: res=%+v err=%v", res, err)
	}
	res, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "inbox", Arguments: map[string]any{}})
	if ms := messages(res.StructuredContent.(map[string]any)); len(ms) != 0 {
		t.Fatalf("tras ack queda %v", ms)
	}
}

func TestInboxNotConfigured(t *testing.T) {
	// Sin Inbox en Deps las rutas existen igual: el 401 de auth precede y el
	// handler responde 503 ya autenticado.
	st := setupNoInbox(t)
	if resp, _ := get(t, st+"/inbox"); resp.StatusCode != 503 {
		t.Fatalf("sin Inbox → %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, st+"/inbox/abc/ack", nil)
	req.Header.Set("Authorization", "Bearer "+apiToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("ack sin Inbox → %d", resp.StatusCode)
	}
}

// setupNoInbox arma el server sin Deps.Inbox (rutas registradas: 503 ya autenticado).
func setupNoInbox(t *testing.T) string {
	t.Helper()
	f := telegramtest.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "agent-notify.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	tg := telegram.New(f.URL, telegramtest.Token, quiet)
	svc := notify.NewService(tg, st, "-1001", quiet)
	asks := ask.New(tg, svc, st, ask.Config{Allowed: map[int64]bool{42: true}}, quiet)
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{Notify: svc, Ask: asks, APIToken: apiToken, Log: quiet}))
	t.Cleanup(srv.Close)
	return srv.URL
}
