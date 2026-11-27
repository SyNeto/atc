package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-notify/internal/httpapi"
	"agent-notify/internal/mcpserver"
	"agent-notify/internal/notify"
	"agent-notify/internal/store"
	"agent-notify/internal/telegram"
	"agent-notify/internal/telegram/telegramtest"
)

const apiToken = "0123456789abcdef0123456789abcdef"

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func setup(t *testing.T) (*httptest.Server, *telegramtest.Fake) {
	t.Helper()
	f := telegramtest.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "topics.json"))
	if err != nil {
		t.Fatal(err)
	}
	tg := telegram.New(f.URL, telegramtest.Token, quiet,
		telegram.WithSleep(func(context.Context, time.Duration) error { return nil }))
	svc := notify.NewService(tg, st, "-1001", quiet)
	srv := httptest.NewServer(httpapi.New(svc, apiToken, mcpserver.New(svc, "test", quiet), quiet))
	t.Cleanup(srv.Close)
	return srv, f
}

func post(t *testing.T, url, auth, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp, m
}

func TestHealthzNoAuth(t *testing.T) {
	srv, _ := setup(t)
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v %v", resp, err)
	}
}

func TestAuth401(t *testing.T) {
	srv, f := setup(t)
	for _, auth := range []string{"", "Bearer nope", "Basic " + apiToken, apiToken, "Bearer " + apiToken + "x"} {
		for _, path := range []string{"/notify", "/mcp"} {
			resp, _ := post(t, srv.URL+path, auth, `{"message":"x"}`)
			if resp.StatusCode != 401 {
				t.Errorf("%s auth=%q → %d", path, auth, resp.StatusCode)
			}
		}
	}
	if len(f.Calls("")) != 0 {
		t.Fatal("no debe llegar a Telegram sin auth")
	}
}

func TestNotifyOK(t *testing.T) {
	srv, f := setup(t)
	resp, m := post(t, srv.URL+"/notify", "Bearer "+apiToken, `{"message":"hola","status":"success","agent":"curl"}`)
	if resp.StatusCode != 200 || m["ok"] != true || m["message_id"] == nil {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	if !strings.HasPrefix(f.Calls("sendMessage")[0].Params["text"].(string), "✅") {
		t.Fatal("formato inesperado")
	}
}

func TestNotifyBadRequest(t *testing.T) {
	srv, _ := setup(t)
	for _, body := range []string{`{}`, `nope`, `{"message":"x","status":"meh"}`} {
		resp, m := post(t, srv.URL+"/notify", "Bearer "+apiToken, body)
		if resp.StatusCode != 400 || m["ok"] != false {
			t.Errorf("%s → %d %v", body, resp.StatusCode, m)
		}
	}
}

func TestNotifyUpstreamErrorNoTokenLeak(t *testing.T) {
	srv, f := setup(t)
	f.Enqueue("sendMessage", telegramtest.Reply{Status: 403, Body: `{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked"}`})
	resp, m := post(t, srv.URL+"/notify", "Bearer "+apiToken, `{"message":"x"}`)
	if resp.StatusCode != 502 || strings.Contains(m["error"].(string), telegramtest.Token) {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
}

type bearer struct{ rt http.RoundTripper }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+apiToken)
	return b.rt.RoundTrip(r)
}

func TestMCPToolListedAndCallable(t *testing.T) {
	srv, f := setup(t)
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

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != "notify" || !strings.Contains(tools.Tools[0].Description, "NO la uses") {
		t.Fatalf("tools=%+v", tools.Tools)
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "notify", Arguments: map[string]any{
		"message": "desde mcp", "status": "waiting", "agent": "claude-code", "topic": "mcp-test",
	}})
	if err != nil || res.IsError {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(f.Calls("sendMessage")) != 1 || len(f.Calls("createForumTopic")) != 1 {
		t.Fatal("no llegó a Telegram")
	}

	// Error de validación → IsError, no error de protocolo.
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "notify", Arguments: map[string]any{"message": "x", "status": "meh"}})
	if err != nil || !res.IsError {
		t.Fatalf("esperaba IsError: res=%+v err=%v", res, err)
	}
}
