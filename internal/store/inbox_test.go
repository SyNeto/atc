package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestInboxAddListAck(t *testing.T) {
	s := openTemp(t)
	defer s.Close()

	// CreatedAt explícito para probar el orden (no depende del reloj).
	id2, err := s.InboxAdd(InboxMsg{ChatID: "-1001", UserID: 7, UserName: "Ana",
		Text: "corre los tests", CreatedAt: time.Unix(200, 0)})
	if err != nil {
		t.Fatal(err)
	}
	id1, err := s.InboxAdd(InboxMsg{ChatID: "-1001", ThreadID: 3, UserID: 8, UserName: "Beto",
		Text: "/t despliega", ReplyToMessageID: 555, CreatedAt: time.Unix(100, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if id1 == "" || id2 == "" || id1 == id2 {
		t.Fatalf("ids: %q %q", id1, id2)
	}

	ms, err := s.InboxListUnacked(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 {
		t.Fatalf("quiero 2 mensajes, tengo %d", len(ms))
	}
	// Orden ascendente por created_at, aunque se insertaron al revés.
	if ms[0].ID != id1 || ms[0].CreatedAt.Unix() != 100 {
		t.Errorf("ms[0] = %+v, quiero id %q", ms[0], id1)
	}
	if ms[1].ID != id2 || ms[1].CreatedAt.Unix() != 200 {
		t.Errorf("ms[1] = %+v, quiero id %q", ms[1], id2)
	}
	if ms[0].AckedAt != (time.Time{}) {
		t.Errorf("sin ack, AckedAt debe ser cero: %+v", ms[0])
	}
	// Los campos viajan completos.
	if ms[0].ThreadID != 3 || ms[0].ReplyToMessageID != 555 || ms[0].UserName != "Beto" ||
		ms[0].Text != "/t despliega" || ms[0].ChatID != "-1001" || ms[0].UserID != 8 {
		t.Errorf("campos: %+v", ms[0])
	}

	// limit: solo el más viejo.
	ms, err = s.InboxListUnacked(1)
	if err != nil || len(ms) != 1 || ms[0].ID != id1 {
		t.Fatalf("limit 1: %+v %v", ms, err)
	}

	// Ack: true la primera vez, false las siguientes (idempotente) y con el
	// acked_at ya fijado (no se pisa).
	ok, err := s.InboxAck(id1)
	if err != nil || !ok {
		t.Fatalf("ack: %v %v", ok, err)
	}
	if ok, err := s.InboxAck(id1); err != nil || ok {
		t.Fatalf("re-ack: %v %v, quiero false", ok, err)
	}
	ms, _ = s.InboxListUnacked(10)
	if len(ms) != 1 || ms[0].ID != id2 {
		t.Fatalf("tras ack: %+v", ms)
	}

	// Ack de un id que no existe: false, sin error.
	if ok, err := s.InboxAck("noexiste"); err != nil || ok {
		t.Fatalf("ack inexistente: %v %v", ok, err)
	}

	// InboxGet: existe y ErrNotFound para el que no.
	if got, err := s.InboxGet(ms[0].ID); err != nil || got.Text != ms[0].Text {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := s.InboxGet("noexiste"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get inexistente: %v", err)
	}

	// limit <= 0 = sin límite (con un solo mensaje, el resultado es igual al
	// default de antes; el cambio de semántica se cubre con limit<=0 aquí).
	if ms, err = s.InboxListUnacked(0); err != nil || len(ms) != 1 {
		t.Fatalf("limit 0: %+v %v", ms, err)
	}
}

// Una base de una versión anterior (sin tabla inbox) se migra al abrir: el
// esquema aditivo crea la tabla y el índice, y lo viejo sigue intacto.
func TestInboxSchemaMigratesExistingDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE topics (name TEXT PRIMARY KEY, thread_id INTEGER NOT NULL);
INSERT INTO topics VALUES('deploys', 3);`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	for round := 0; round < 2; round++ { // abrir dos veces: idempotente
		s, err := Open(path, "")
		if err != nil {
			t.Fatalf("Open (vuelta %d): %v", round, err)
		}
		if id, ok := s.Get("deploys"); !ok || id != 3 {
			t.Errorf("vuelta %d: Get(deploys) = %d %v, quiero 3", round, id, ok)
		}
		if _, err := s.InboxAdd(InboxMsg{ChatID: "-1001", UserID: 7, UserName: "Ana", Text: "hola"}); err != nil {
			t.Fatalf("vuelta %d: InboxAdd: %v", round, err)
		}
		ms, err := s.InboxListUnacked(10)
		if err != nil || len(ms) != round+1 {
			t.Fatalf("vuelta %d: InboxListUnacked: %+v %v", round, ms, err)
		}
		s.Close()
	}
}
