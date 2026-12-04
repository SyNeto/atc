#!/usr/bin/env bash
# Prueba E2E del stage contra el mock de Telegram: salud, autenticación,
# notify, ask con botones (respuesta autorizada y no autorizada), ack,
# respuesta libre por reply, cancelación y MCP. Requiere el stage arriba
# (stage/up.sh). Sale 0 si todo pasó.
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

echo "== resultado: $pass ✔ / $fail ✘ =="
[ "$fail" -eq 0 ]
