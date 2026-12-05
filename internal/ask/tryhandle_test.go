package ask_test

import (
	"context"
	"testing"

	"atc/internal/ask"
	"atc/internal/store"
)

// TryHandleMessage es el camino del router del inbox (regla 2): un reply a la
// pregunta pendiente se registra y regresa answered=true.
func TestTryHandleMessageAnswersPending(t *testing.T) {
	e := setup(t)
	q, err := e.asks.Ask(context.Background(), "test", ask.Request{Question: "¿Corres los tests?"})
	if err != nil {
		t.Fatal(err)
	}
	if !e.asks.TryHandleMessage(context.Background(), reply(q.MessageID, me, "sí, en verde").Message) {
		t.Fatal("reply a pregunta pendiente: quiero answered=true")
	}
	got, err := e.st.GetQuestion(q.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusAnswered || got.AnswerText != "sí, en verde" || got.AnswerVia != "telegram" {
		t.Errorf("pregunta tras el reply: %+v", got)
	}
}

// Un reply al bot que no corresponde a ninguna pregunta (ni a un prompt de
// ForceReply) regresa false y no toca nada: el router lo mandará al inbox.
func TestTryHandleMessageNotAQuestion(t *testing.T) {
	e := setup(t)
	// El mensaje 555 del bot no es ninguna pregunta ni prompt.
	if e.asks.TryHandleMessage(context.Background(), reply(555, me, "ya lo vi").Message) {
		t.Fatal("reply a mensaje sin pregunta: quiero false")
	}
}

// Las mismas validaciones de handleReply: pregunta con botones (sin texto
// libre), ya respondida, o de un usuario no autorizado → false.
func TestTryHandleMessageValidations(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	// Con opciones y sin allow_text, el texto libre no vale.
	q, err := e.asks.Ask(ctx, "test", ask.Request{Question: "¿Despliego?", Options: []string{"Sí", "No"}})
	if err != nil {
		t.Fatal(err)
	}
	if e.asks.TryHandleMessage(ctx, reply(q.MessageID, me, "sí").Message) {
		t.Fatal("reply de texto en pregunta sin allow_text: quiero false")
	}

	// Ya respondida (pierde la carrera) → false.
	q2, err := e.asks.Ask(ctx, "test", ask.Request{Question: "¿Corres?"})
	if err != nil {
		t.Fatal(err)
	}
	if !e.asks.TryHandleMessage(ctx, reply(q2.MessageID, me, "primero").Message) {
		t.Fatal("primera respuesta: quiero true")
	}
	if e.asks.TryHandleMessage(ctx, reply(q2.MessageID, stranger, "segundo").Message) {
		t.Fatal("segunda respuesta: quiero false")
	}

	// Usuario no autorizado → false y la pregunta sigue pendiente.
	q3, err := e.asks.Ask(ctx, "test", ask.Request{Question: "¿Sigues?"})
	if err != nil {
		t.Fatal(err)
	}
	if e.asks.TryHandleMessage(ctx, reply(q3.MessageID, stranger, "no sé").Message) {
		t.Fatal("respuesta no autorizada: quiero false")
	}
	if got, _ := e.st.GetQuestion(q3.ID); got.Status != store.StatusPending {
		t.Errorf("estado = %s, quiero pending", got.Status)
	}
}
