package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func startMock(t *testing.T) (string, *http.Client) {
	t.Helper()
	srv := httptest.NewServer(newMock(defaultToken).handler())
	t.Cleanup(srv.Close)
	return srv.URL, srv.Client()
}

func post(t *testing.T, url string, body any) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := http.Post(url, "application/json", &buf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func decode[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decodificando %s: %v", resp.Request.URL, err)
	}
	return v
}

// getMe responde el perfil del bot falso.
func TestGetMe(t *testing.T) {
	url, _ := startMock(t)
	resp := post(t, url+"/bot"+defaultToken+"/getMe", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var r struct {
		OK     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatal(err)
	}
	if !r.OK || r.Result.Username != "mock_bot" {
		t.Fatalf("%+v", r)
	}
}

// sendMessage sin thread siempre ok; con thread desconocido da el error 400
// que notify.Service interpreta como tema borrado.
func TestSendMessageThreads(t *testing.T) {
	url, _ := startMock(t)
	bot := url + "/bot" + defaultToken + "/"
	send := func(thread any) int {
		params := map[string]any{"chat_id": "-1001234567890", "text": "hola"}
		if thread != nil {
			params["message_thread_id"] = thread
		}
		return post(t, bot+"sendMessage", params).StatusCode
	}
	if s := send(nil); s != http.StatusOK {
		t.Fatalf("sin thread: status %d", s)
	}
	if s := send(3.0); s != http.StatusBadRequest {
		t.Fatalf("thread desconocido: status %d", s)
	}

	var cr struct {
		Result struct {
			MessageThreadID float64 `json:"message_thread_id"`
		} `json:"result"`
	}
	cr = decode[struct {
		Result struct {
			MessageThreadID float64 `json:"message_thread_id"`
		} `json:"result"`
	}](t, post(t, bot+"createForumTopic", map[string]any{"chat_id": "-1001234567890", "name": "stage"}))
	if s := send(cr.Result.MessageThreadID); s != http.StatusOK {
		t.Fatalf("thread válido: status %d", s)
	}
}

// Update inyectado por /admin/updates sale por getUpdates con update_id
// asignado, y el offset lo confirma.
func TestGetUpdatesConInyeccion(t *testing.T) {
	url, _ := startMock(t)
	admin := url + "/admin"
	bot := url + "/bot" + defaultToken + "/"

	// Sin updates: vacío de inmediato (el offset avanza igual).
	var empty struct {
		Result []any `json:"result"`
	}
	empty = decode[struct {
		Result []any `json:"result"`
	}](t, post(t, bot+"getUpdates", map[string]any{"timeout": 0}))
	if len(empty.Result) != 0 {
		t.Fatalf("esperaba vacío, got %v", empty.Result)
	}

	// Inyecta un callback_query como el que genera un clic en un botón.
	upd := map[string]any{"callback_query": map[string]any{
		"id":   "cb1",
		"from": map[string]any{"id": 123456789, "first_name": "Smoke"},
		"data": "q:abc:0",
	}}
	push := decode[struct {
		UpdateID float64 `json:"update_id"`
	}](t, post(t, admin+"/updates", upd))
	if push.UpdateID == 0 {
		t.Fatal("update_id no asignado")
	}

	// Long poll: debe regresar pronto con el update.
	var got struct {
		Result []struct {
			UpdateID      float64 `json:"update_id"`
			CallbackQuery struct {
				Data string `json:"data"`
			} `json:"callback_query"`
		} `json:"result"`
	}
	got = decode[struct {
		Result []struct {
			UpdateID      float64 `json:"update_id"`
			CallbackQuery struct {
				Data string `json:"data"`
			} `json:"callback_query"`
		} `json:"result"`
	}](t, post(t, bot+"getUpdates", map[string]any{"timeout": 2}))
	if len(got.Result) != 1 || got.Result[0].CallbackQuery.Data != "q:abc:0" ||
		got.Result[0].UpdateID != push.UpdateID {
		t.Fatalf("%+v", got.Result)
	}

	// Offset confirmado: ya no aparece.
	empty = decode[struct {
		Result []any `json:"result"`
	}](t, post(t, bot+"getUpdates", map[string]any{"timeout": 0,
		"offset": push.UpdateID + 1}))
	if len(empty.Result) != 0 {
		t.Fatalf("el offset debió descartarlo: %v", empty.Result)
	}
}

// Los métodos del bot gobernador: close/reopen/pin/unpin responden ok sobre
// un thread válido y delete lo elimina (después sendMessage sobre ese thread
// da "message thread not found", como en la API real).
func TestGobernadorMetodos(t *testing.T) {
	url, _ := startMock(t)
	bot := url + "/bot" + defaultToken + "/"
	chat := "-1001234567890"

	cr := decode[struct {
		Result struct {
			MessageThreadID float64 `json:"message_thread_id"`
		} `json:"result"`
	}](t, post(t, bot+"createForumTopic", map[string]any{"chat_id": chat, "name": "stage"}))
	th := cr.Result.MessageThreadID
	if th == 0 {
		t.Fatal("thread no asignado")
	}

	ok := func(method string, params map[string]any) {
		t.Helper()
		resp := post(t, bot+method, params)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", method, resp.StatusCode)
		}
		var r struct {
			OK bool `json:"ok"`
		}
		r = decode[struct {
			OK bool `json:"ok"`
		}](t, resp)
		if !r.OK {
			t.Fatalf("%s: ok=false", method)
		}
	}
	ok("closeForumTopic", map[string]any{"chat_id": chat, "message_thread_id": th})
	ok("reopenForumTopic", map[string]any{"chat_id": chat, "message_thread_id": th})
	ok("pinChatMessage", map[string]any{"chat_id": chat, "message_id": 101.0})
	ok("unpinAllChatMessages", map[string]any{"chat_id": chat})
	ok("deleteForumTopic", map[string]any{"chat_id": chat, "message_thread_id": th})

	// Borrado el tema, sendMessage sobre el thread da el error de la API real.
	if s := post(t, bot+"sendMessage", map[string]any{"chat_id": chat,
		"message_thread_id": th, "text": "hola"}).StatusCode; s != http.StatusBadRequest {
		t.Fatalf("sendMessage tras delete: status %d", s)
	}
}

// Threads inexistentes: delete y close dan 400 con el mismo body que la API
// real ("Bad Request: message thread not found").
func TestGobernadorThreadInexistente(t *testing.T) {
	url, _ := startMock(t)
	bot := url + "/bot" + defaultToken + "/"
	chat := "-1001234567890"

	for _, method := range []string{"deleteForumTopic", "closeForumTopic"} {
		resp := post(t, bot+method, map[string]any{"chat_id": chat, "message_thread_id": 999.0})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s inexistente: status %d", method, resp.StatusCode)
		}
		var r struct {
			OK          bool   `json:"ok"`
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
		}
		r = decode[struct {
			OK          bool   `json:"ok"`
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
		}](t, resp)
		if r.OK || r.ErrorCode != 400 ||
			r.Description != "Bad Request: message thread not found" {
			t.Fatalf("%s inexistente: %+v", method, r)
		}
	}
}

// /admin/calls registra params de las llamadas y filtra por método.
func TestAdminCalls(t *testing.T) {
	url, _ := startMock(t)
	bot := url + "/bot" + defaultToken + "/"
	post(t, bot+"sendMessage", map[string]any{"chat_id": "-1001234567890", "text": "uno"})
	post(t, bot+"editMessageText", map[string]any{"chat_id": "-1001234567890", "text": "dos"})

	var got struct {
		Calls []struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		} `json:"calls"`
	}
	got = decode[struct {
		Calls []struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		} `json:"calls"`
	}](t, mustGet(t, url+"/admin/calls?method=sendMessage"))
	if len(got.Calls) != 1 || got.Calls[0].Params["text"] != "uno" {
		t.Fatalf("%+v", got.Calls)
	}

	// Reset borra todo.
	post(t, url+"/admin/reset", nil)
	var after struct {
		Calls []struct {
			Method string `json:"method"`
		} `json:"calls"`
	}
	after = decode[struct {
		Calls []struct {
			Method string `json:"method"`
		} `json:"calls"`
	}](t, mustGet(t, url+"/admin/calls"))
	if len(after.Calls) != 0 {
		t.Fatalf("reset no limpió: %+v", after.Calls)
	}
}

// Ruta sin token correcto: 404, como la API real.
func TestRutaSinToken(t *testing.T) {
	url, _ := startMock(t)
	if resp := post(t, url+"/bototro-token/getMe", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if resp := post(t, url+"/metodoInexistente", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func mustGet(t *testing.T, url string) *http.Response {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", url, resp.StatusCode)
	}
	return resp
}
