#!/usr/bin/env bash
# Prueba E2E del stage contra el mock de Telegram: salud, autenticación,
# notify, ask con botones (respuesta autorizada y no autorizada), ack,
# respuesta libre por reply, cancelación, MCP, recuperación de thread borrado
# e inbox (reply al bot y /t con ack). Requiere el stage arriba (stage/up.sh).
# Sale 0 si todo pasó.
set -euo pipefail
cd "$(dirname "$0")/.." # raíz del repo

PORT="${ATC_STAGE_PORT:-8877}"
MOCKPORT="${MOCK_ADMIN_PORT:-8899}"
BASE="http://127.0.0.1:$PORT"
MOCK="http://127.0.0.1:$MOCKPORT"
CHAT_ID="-1001234567890"
USER_ID=123456789

set -a; source stage/.env; set +a
AUTH="Authorization: Bearer ${ATC_API_TOKEN:?ATC_API_TOKEN en stage/.env}"

pass=0; fail=0
ok()  { echo " ✔ $*"; pass=$((pass+1)); }
bad() { echo " ✘ $*"; fail=$((fail+1)); }
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
contains() { printf %s "$1" | grep -q "$2"; }
field() { printf %s "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -1 | cut -d'"' -f4; }
num()   { printf %s "$1" | grep -o "\"$2\":[0-9]*" | head -1 | cut -d: -f2; }

# Inyecta un update en el mock (simula a un usuario de Telegram).
inject() { curl -sf -X POST "$MOCK/admin/updates" -H 'Content-Type: application/json' -d "$1" >/dev/null; }
click() { # <q_id> <suffix> <from_id>
	inject "{\"callback_query\":{\"id\":\"cb-$RANDOM-$3\",\"from\":{\"id\":$3,\"first_name\":\"Smoke\"},\"data\":\"q:$1:$2\"}}"
}
reply() { # <msg_id> <texto>
	inject "{\"message\":{\"message_id\":999,\"text\":\"$2\",\"from\":{\"id\":$USER_ID,\"first_name\":\"Smoke\"},\"chat\":{\"id\":$CHAT_ID,\"title\":\"Stage\",\"type\":\"supergroup\"},\"reply_to_message\":{\"message_id\":$1}}}"
}

echo "== stage smoke: $BASE (mock $MOCK) =="

# 1) Salud y autenticación
H=$(curl -sf "$BASE/healthz")
if contains "$H" '"ok":true'; then ok "healthz responde"; else bad "healthz: $H"; fi
C=$(code -X POST "$BASE/notify" -H 'Content-Type: application/json' -d '{"message":"x"}')
if [ "$C" = 401 ]; then ok "sin bearer → 401"; else bad "sin bearer esperaba 401, got $C"; fi
C=$(code -X POST "$BASE/notify" -H "Authorization: Bearer token-incorrecto" -d '{"message":"x"}')
if [ "$C" = 401 ]; then ok "bearer incorrecto → 401"; else bad "bearer incorrecto esperaba 401, got $C"; fi

# 2) Mock en cero
curl -sf -X POST "$MOCK/admin/reset" >/dev/null

# 3) notify llega al mock con el chat_id del stage
N=$(curl -sf -X POST "$BASE/notify" -H "$AUTH" -H 'Content-Type: application/json' \
	-d '{"message":"prueba de stage","status":"success","agent":"smoke","project":"stage"}')
if [ "$(num "$N" message_id)" -gt 0 ] 2>/dev/null && contains "$N" '"ok":true'; then
	ok "notify → message_id $(num "$N" message_id)"
else
	bad "notify: $N"
fi
CALLS=$(curl -sf "$MOCK/admin/calls?method=sendMessage")
if contains "$CALLS" "\"chat_id\":\"$CHAT_ID\"" && contains "$CALLS" 'prueba de stage'; then
	ok "mock recibió sendMessage con chat_id del stage"
else
	bad "mock no vio el sendMessage: $CALLS"
fi

# 4) ask con botones: clic no autorizado no responde; el autorizado sí
Q=$(curl -sf -X POST "$BASE/questions" -H "$AUTH" -H 'Content-Type: application/json' \
	-d '{"question":"¿Stage ok?","options":["Sí","No"],"agent":"smoke","project":"stage"}')
QID=$(field "$Q" id); QMSG=$(num "$Q" message_id)
if [ -n "$QID" ] && contains "$Q" '"status":"pending"' && [ "$QMSG" -gt 0 ] 2>/dev/null; then
	ok "pregunta creada: $QID (msg $QMSG)"
else
	bad "createQuestion: $Q"; exit 1
fi

click "$QID" 0 99999999 # clic de un usuario no autorizado
sleep 1
if contains "$(curl -sf -H "$AUTH" "$BASE/questions/$QID")" '"status":"pending"'; then
	ok "clic no autorizado no cambió la pregunta"
else
	bad "un usuario no autorizado respondió"
fi

click "$QID" 0 "$USER_ID"
A=$(curl -sf -H "$AUTH" "$BASE/questions/$QID?wait=10")
if contains "$A" '"status":"answered"' && contains "$A" '"option":"Sí"' && contains "$A" '"answered_via":"telegram"'; then
	ok "clic autorizado → respuesta «Sí» vía telegram"
else
	bad "respuesta: $A"
fi

ACK=$(curl -sf -X POST "$BASE/questions/$QID/ack" -H "$AUTH")
if contains "$ACK" '"acked":true'; then ok "ack registrado"; else bad "ack: $ACK"; fi

# 5) Respuesta libre por reply
Q2=$(curl -sf -X POST "$BASE/questions" -H "$AUTH" -H 'Content-Type: application/json' \
	-d '{"question":"Escribe giberish","allow_text":true,"agent":"smoke"}')
Q2ID=$(field "$Q2" id); Q2MSG=$(num "$Q2" message_id)
click "$Q2ID" t "$USER_ID"   # botón ✍️ que pide texto libre
sleep 1
reply "$Q2MSG" "Hola wasabi Tangamandapio"
A2=$(curl -sf -H "$AUTH" "$BASE/questions/$Q2ID?wait=10")
if contains "$A2" '"status":"answered"' && contains "$A2" 'Tangamandapio'; then
	ok "respuesta libre recibida"
else
	bad "texto libre: $A2"
fi

# 6) Cancelación
Q3=$(curl -sf -X POST "$BASE/questions" -H "$AUTH" -H 'Content-Type: application/json' \
	-d '{"question":"Se cancela","options":["A","B"]}')
Q3ID=$(field "$Q3" id)
curl -sf -X DELETE "$BASE/questions/$Q3ID" -H "$AUTH" >/dev/null
if contains "$(curl -sf -H "$AUTH" "$BASE/questions/$Q3ID")" '"status":"cancelled"'; then
	ok "cancelación"
else
	bad "cancelación"
fi

# 7) MCP: initialize con bearer válido; el incorrecto da 401
M=$(curl -s -X POST "$BASE/mcp" -H "$AUTH" \
	-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
	-d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}')
if contains "$M" '"serverInfo"' && contains "$M" '"atc"'; then ok "MCP initialize (streamable HTTP)"; else bad "MCP: $M"; fi
C=$(code -X POST "$BASE/mcp" -H "Authorization: Bearer equivocado" \
	-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
	-d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}')
if [ "$C" = 401 ]; then ok "MCP sin bearer → 401"; else bad "MCP esperaba 401, got $C"; fi

# 8) Recuperación de thread borrado (con el mock: determinística, a diferencia
#    de Telegram real, que puede seguir aceptando mensajes a un tema borrado).
# TELEGRAM_BOT_TOKEN y TELEGRAM_CHAT_ID ya vienen del stage/.env cargado arriba.
NT=$(curl -sf -X POST "$BASE/notify" -H "$AUTH" -H 'Content-Type: application/json' \
	-d '{"message":"crea el topic para la prueba de recuperación","topic":"recup-mock"}')
NT_T=$(num "$NT" thread_id)
if [ -n "$NT_T" ] && [ "$NT_T" -gt 0 ] 2>/dev/null; then
	ok "topic «recup-mock» creado (thread $NT_T)"
	curl -sf -H 'Content-Type: application/json' "$MOCK/bot$TELEGRAM_BOT_TOKEN/deleteForumTopic" \
		-d "{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$NT_T}" >/dev/null
	NR=$(curl -sf -X POST "$BASE/notify" -H "$AUTH" -H 'Content-Type: application/json' \
		-d '{"message":"tras borrar el topic, atc debe recrearlo","topic":"recup-mock"}')
	NR_T=$(num "$NR" thread_id)
	if [ -n "$NR_T" ] && [ "$NR_T" != "$NT_T" ]; then
		ok "recuperación de thread borrado: $NT_T → $NR_T"
	else
		bad "recuperación de thread borrado: thread $NR_T"
	fi
else
	bad "notify al topic «recup-mock»: $NT"
fi

# 9) Inbox usuario→agente: un reply a un mensaje del propio bot y un comando
#    /t entran al inbox; el ack los retira. El reply apunta a un message_id
#    INVENTADO (999999): a atc solo le importa el from.id del reply (987654 es
#    el id del bot en el mock, ver getMe). El poller es on-demand: sin
#    preguntas pendientes no lee updates, así que lo ponemos a escuchar con
#    /admin/seen?listen=… (la misma vía que 'atc whoami') mientras dura la
#    sección; si el mensaje no aparece en ~10 s, reinyectamos UNA vez y
#    esperamos hasta ~25 s más (el poller puede estar en su pausa de 30 s).
BOT_ID=987654
inbox_get() { curl -sf -H "$AUTH" "$BASE/inbox" 2>/dev/null || true; }
inbox_wait() { # <$1 texto> <$2 s máx> → imprime la última lista; exit 1 si no apareció
	local deadline=$((SECONDS + $2)) R=""
	while :; do
		R=$(inbox_get)
		if contains "$R" "$1"; then
			printf %s "$R"
			return 0
		fi
		[ "$SECONDS" -ge "$deadline" ] && break
		sleep 2
	done
	printf %s "$R"
	return 1
}
inbox_id() { # <$1 subcadena del texto> → id del primer mensaje sin ack que la contenga
	inbox_get | python3 -c '
import json, sys
sub = sys.argv[1]
try:
    ms = json.load(sys.stdin)["messages"]
except Exception:
    sys.exit(0)
for m in ms:
    if not m.get("acked") and sub in m.get("text", ""):
        print(m["id"])
        break
' "$1" 2>/dev/null || true
}
inject_reply_bot() { # reply al mensaje inventado 999999 escrito por el bot (id $BOT_ID)
	inject "{\"message\":{\"message_id\":777,\"text\":\"saca los tests por favor\",\"from\":{\"id\":$USER_ID,\"first_name\":\"Smoke\"},\"chat\":{\"id\":$CHAT_ID,\"title\":\"Stage\",\"type\":\"supergroup\"},\"reply_to_message\":{\"message_id\":999999,\"from\":{\"id\":$BOT_ID,\"first_name\":\"Mock\"}}}}"
}
inject_t() { # comando /t sin reply: entra al inbox por regla propia
	inject "{\"message\":{\"message_id\":778,\"text\":\"/t recordá rotar el token\",\"from\":{\"id\":$USER_ID,\"first_name\":\"Smoke\"},\"chat\":{\"id\":$CHAT_ID,\"title\":\"Stage\",\"type\":\"supergroup\"}}}"
}
inbox_case() { # <$1 etiqueta> <$2 texto> <$3 función de inyección>
	local R="" ID
	$3
	R=$(inbox_wait "$2" 10) || true
	if ! contains "$R" "$2"; then
		$3 # reintento único de la inyección (getUpdates en frío / pausa del poller)
		R=$(inbox_wait "$2" 25) || true
	fi
	if contains "$R" "$2" && contains "$R" '"acked":false' && ID=$(inbox_id "$2") && [ -n "$ID" ]; then
		ok "$1 (id $ID)"
		if contains "$(curl -sf -X POST "$BASE/inbox/$ID/ack" -H "$AUTH" || true)" '"acked":true'; then
			ok "$1: ack registrado"
		else
			bad "$1: ack falló"
		fi
		# Por si el reintento duplicó el mensaje: ack a los repetidos restantes.
		while ID=$(inbox_id "$2") && [ -n "$ID" ]; do
			curl -sf -X POST "$BASE/inbox/$ID/ack" -H "$AUTH" >/dev/null 2>&1 || true
		done
		if ! contains "$(inbox_get)" "$2"; then
			ok "$1: tras el ack ya no aparece"
		else
			bad "$1: sigue en el inbox tras el ack"
		fi
	else
		bad "$1: no apareció en el inbox (lista: $R)"
	fi
}
curl -sf -H "$AUTH" "$BASE/admin/seen?listen=35" >/dev/null 2>&1 & WAKE=$!
sleep 1
inbox_case "inbox: reply al bot" "saca los tests por favor" inject_reply_bot
inbox_case "inbox: /t" "/t recordá rotar el token" inject_t
kill "$WAKE" 2>/dev/null || true
wait "$WAKE" 2>/dev/null || true

# 10) Etiquetas y feedback (canal abierto): un reply que es SOLO etiquetas
#     (@a @b) no es respuesta ni orden — no consume preguntas, no entra al
#     inbox y no reacciona. Con contenido ("@fulano revisa esto") SÍ responde
#     y deja reacción 👏; un reply a notificación del bot con contenido entra
#     al inbox con reacción 👍.
echo "== etiquetas y feedback =="
curl -sf -X POST "$MOCK/admin/reset" >/dev/null
nreacts() { curl -sf "$MOCK/admin/calls?method=setMessageReaction" 2>/dev/null | grep -o '"emoji"' | wc -l; }
reacts() { curl -sf "$MOCK/admin/calls?method=setMessageReaction" 2>/dev/null || echo "[]"; }

QE=$(curl -sf -X POST "$BASE/questions" -H "$AUTH" -H 'Content-Type: application/json' \
	-d '{"question":"¿Dominio nuevo?","allow_text":true,"agent":"smoke"}')
QEID=$(field "$QE" id); QEMSG=$(num "$QE" message_id)
click "$QEID" t "$USER_ID"
sleep 1

# 10a) etiqueta pura: pregunta sigue pending, inbox vacío, cero reacciones
reply "$QEMSG" "@fulano @betope 👏"
sleep 2
if contains "$(curl -sf -H "$AUTH" "$BASE/questions/$QEID")" '"status":"pending"'; then
	ok "etiqueta pura no consume la pregunta"
else
	bad "etiqueta pura respondió la pregunta"
fi
if contains "$(inbox_get)" '@fulano'; then
	bad "etiqueta pura capturada al inbox"
else
	ok "etiqueta pura no entra al inbox"
fi
if [ "$(nreacts)" -eq 0 ]; then
	ok "etiqueta pura no reacciona"
else
	bad "etiqueta pura generó $(nreacts) reacciones"
fi

# 10b) mención con contenido: responde y reacciona 👏
reply "$QEMSG" "@fulano revisa esto"
AB=$(curl -sf -H "$AUTH" "$BASE/questions/$QEID?wait=10")
if contains "$AB" '"status":"answered"' && contains "$AB" '@fulano revisa esto'; then
	ok "mención con contenido responde la pregunta"
else
	bad "mención con contenido: $AB"
fi
if contains "$(reacts)" '"message_id":999' && contains "$(reacts)" '👏'; then
	ok "react 👏 en la respuesta"
else
	bad "falta react 👏: $(reacts)"
fi

# 10c) reply a notificación del bot con contenido: inbox + react 👍
curl -sf -H "$AUTH" "$BASE/admin/seen?listen=35" >/dev/null 2>&1 & WAKE3=$!
sleep 1
inject_reply_bot2() {
	inject "{\"message\":{\"message_id\":780,\"text\":\"etiqueta a fulano con esto\",\"from\":{\"id\":$USER_ID,\"first_name\":\"Smoke\"},\"chat\":{\"id\":$CHAT_ID,\"title\":\"Stage\",\"type\":\"supergroup\"},\"reply_to_message\":{\"message_id\":999999,\"from\":{\"id\":$BOT_ID,\"first_name\":\"Mock\"}}}}"
}
inject_reply_bot2
R3=$(inbox_wait "etiqueta a fulano con esto" 10) || true
if ! contains "$R3" "etiqueta a fulano con esto"; then
	inject_reply_bot2
	R3=$(inbox_wait "etiqueta a fulano con esto" 25) || true
fi
if contains "$R3" "etiqueta a fulano con esto"; then
	ok "reply con contenido entra al inbox"
else
	bad "reply con contenido no capturado: $R3"
fi
if contains "$(reacts)" '"message_id":780' && contains "$(reacts)" '👍'; then
	ok "react 👍 en el reply a inbox"
else
	bad "falta react 👍: $(reacts)"
fi
while ID=$(inbox_id "etiqueta a fulano con esto") && [ -n "$ID" ]; do
	curl -sf -X POST "$BASE/inbox/$ID/ack" -H "$AUTH" >/dev/null 2>&1 || true
done
kill "$WAKE3" 2>/dev/null || true
wait "$WAKE3" 2>/dev/null || true

echo "== resultado: $pass ✔ / $fail ✘ =="
[ "$fail" -eq 0 ]
