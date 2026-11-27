package notify

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestEscape(t *testing.T) {
	got := Escape(`a & b <script>x</script>`)
	want := "a &amp; b &lt;script&gt;x&lt;/script&gt;"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestEmoji(t *testing.T) {
	for st, e := range map[string]string{"success": "✅", "error": "❌", "info": "ℹ️", "waiting": "⏳", "raro": "ℹ️"} {
		if Emoji(st) != e {
			t.Errorf("%s → %s", st, Emoji(st))
		}
	}
}

func TestNormalize(t *testing.T) {
	r := Request{Message: "  hola "}
	if err := r.Normalize(); err != nil || r.Status != "info" || r.Message != "hola" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []Request{{}, {Message: "x", Status: "nope"}, {Message: "x", Topic: strings.Repeat("a", 129)}} {
		if err := bad.Normalize(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: esperaba ErrInvalid, got %v", bad, err)
		}
	}
}

func TestFormatHeader(t *testing.T) {
	got := Format(Request{Message: "a<b", Title: "T&T", Status: "success", Agent: "claude-code", Project: "tbot", Host: "mac"})
	want := "✅ <b>T&amp;T</b>\n<i>claude-code · tbot · mac</i>\n\na&lt;b"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if got := Format(Request{Message: "x", Status: "waiting"}); got != "⏳\n\nx" {
		t.Fatalf("sin título/meta: %q", got)
	}
}

// visible quita las etiquetas y des-escapa: aproxima lo que cuenta Telegram.
func visible(s string) string {
	r := strings.NewReplacer("<b>", "", "</b>", "", "<i>", "", "</i>", "", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'")
	return r.Replace(s)
}

func TestFormatTruncate(t *testing.T) {
	cases := map[string]string{
		"ascii":   strings.Repeat("a", 5000),
		"escapes": strings.Repeat("&<", 3000), // cada char se vuelve entidad
		"emoji":   strings.Repeat("😀", 3000),  // 2 unidades UTF-16 c/u
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			out := Format(Request{Message: body, Title: "t", Status: "error", Agent: "a"})
			n := len(utf16.Encode([]rune(visible(out))))
			if n > MaxLen {
				t.Fatalf("visible=%d > %d", n, MaxLen)
			}
			if n < MaxLen-2 {
				t.Fatalf("recortó de más: %d", n)
			}
			if !strings.HasSuffix(out, TruncatedSuffix) {
				t.Fatal("falta sufijo")
			}
			// no debe partir entidades
			if i := strings.LastIndex(out, "&"); i >= 0 && !strings.Contains(out[i:], ";") {
				t.Fatalf("entidad partida: %q", out[len(out)-20:])
			}
		})
	}
	short := Format(Request{Message: "corto", Status: "info"})
	if strings.Contains(short, TruncatedSuffix) {
		t.Fatal("no debe truncar mensajes cortos")
	}
}
