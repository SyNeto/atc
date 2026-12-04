#!/usr/bin/env bash
# smoke-real.sh — verificación interactiva del modo real-tg. La corre un
# HUMANO con tokens reales y atc arriba en modo real (stage/up.sh --real);
# NO es ejecutable en CI ni contra el mock (los checks de mock están en
# stage/smoke.sh). Los clics y respuestas llegan desde el celular del
# usuario de TELEGRAM_ALLOWED_USER_IDS; el script espera con timeouts.
#
# Requiere: stage/real/.env-real completo (o ENV_REAL=<ruta>) y atc arriba.
set -euo pipefail
cd -- "$(dirname -- "$0")"
# shellcheck disable=SC1091
. ./lib.sh

env_real_load "${ENV_REAL:-$PWD/.env-real}" \
	TELEGRAM_BOT_TOKEN GOV_BOT_TOKEN TELEGRAM_CHAT_ID ATC_API_TOKEN
export TG_API_BASE="${TG_API_BASE:-${ATC_STAGE_TG_BASE:-https://api.telegram.org}}"

BASE="http://127.0.0.1:${ATC_STAGE_PORT:-8877}"
AUTH="Authorization: Bearer ${ATC_API_TOKEN}"
AGENT="smoke-real"

pass=0 fail=0
ok() { echo " ✔ $*"; pass=$((pass + 1)); }
bad() { echo " ✘ $*"; fail=$((fail + 1)); }
contains() { printf '%s' "$1" | grep -q "$2"; }

# API de atc (siempre con el bearer; -d para POST).
api() { curl -sS -H "$AUTH" -H 'Content-Type: application/json' "$@"; }

# pregunta <json> — crea la pregunta en atc; imprime "id\tmessage_id".
# Si atc no la crea (40x/50x o caído), termina el smoke con el error.
pregunta() {
	local r id mid
	if ! r="$(api -X POST "$BASE/questions" -d "$1")"; then
		echo " ✘ atc inalcanzable creando la pregunta" >&2
		exit 1
	fi
	id="$(json_get "$r" id)"
	mid="$(json_get "$r" message_id)"
	if [ -z "$id" ]; then
		echo " ✘ createQuestion: $r" >&2
		exit 1
	fi
	printf '%s\t%s' "$id" "$mid"
}

# espera_respuesta <id> <segundos> — llama GET /questions/{id}?wait=10 en
# bucle hasta que la pregunta deje de estar pendiente o se acabe el plazo.
# Imprime el último estado; rc 0 = dejó de estar pendiente, 1 = timeout.
espera_respuesta() {
	local id="$1" max="$2" t0=$SECONDS r=""
	while [ "$SECONDS" -lt "$((t0 + max))" ]; do
		if r="$(api "$BASE/questions/$id?wait=10")"; then
			if contains "$r" '"status":"answered"'; then
				printf '%s' "$r"
				return 0
			fi
			if ! contains "$r" '"status":"pending"'; then
				printf '%s' "$r" # cancelled/expired: se evalúa en el caller
				return 0
			fi
		fi
		sleep 2
	done
	printf '%s' "$r"
	return 1
}

# registra en el ledger un message_id del bot SUT para que cleanup lo borre.
a_ledger() { # <message_id>
	local mid="${1:-}"
	if [ -n "$mid" ] && [ "$mid" -gt 0 ] 2>/dev/null; then
		ledger_add_message "$TELEGRAM_CHAT_ID" "$mid"
	fi
}

echo "== smoke real-tg =="
echo " atc: $BASE · Bot API: $TG_API_BASE · chat: $TELEGRAM_CHAT_ID"
echo " Tené el celular a mano: vas a responder varias preguntas por Telegram."

# ── 0) Sanity: bots vivos y atc arriba ───────────────────────────────────
gov_json="$(tg_call "$GOV_BOT_TOKEN" getMe '{}')" || exit 1
sut_json="$(tg_call "$TELEGRAM_BOT_TOKEN" getMe '{}')" || exit 1
echo " bot gobernador: @$(json_get "$gov_json" username) · bot SUT: @$(json_get "$sut_json" username)"
health="$(curl -sS "$BASE/healthz")"
if contains "$health" '"ok":true'; then
	ok "atc arriba y saludable"
else
	echo " ✘ atc no responde bien en $BASE: $health" >&2
	exit 1
fi

# ── 1) notify de prueba + confirmación por Telegram ──────────────────────
echo
echo "→ mandando notify de prueba…"
notif="$(api -X POST "$BASE/notify" \
	-d '{"message":"smoke real-tg: notificación de prueba","status":"success","agent":"'"$AGENT"'"}')"
notif_mid="$(json_get "$notif" message_id)"
if [ -n "$notif_mid" ] && [ "$notif_mid" -gt 0 ] 2>/dev/null; then
	ok "notify entregado (message_id $notif_mid)"
	a_ledger "$notif_mid"
else
	bad "notify: $notif"
fi

q="$(pregunta '{"question":"¿Llegó la notificación con formato correcto?","options":["Sí","No, revisa"],"agent":"'"$AGENT"'"}')"
qid="${q%%$'\t'*}"
a_ledger "${q#*$'\t'}"
echo "→ respondé en Telegram: «¿Llegó la notificación con formato correcto?» (hasta 120 s)"
ans="$(espera_respuesta "$qid" 120)"
if contains "$ans" '"status":"answered"'; then
	case "$(json_get "$ans" answer.option)" in
		Sí) ok "el usuario confirmó la notificación" ;;
		*) bad "el usuario reportó problemas con la notificación" ;;
	esac
else
	bad "la pregunta $qid quedó sin responder o expiró: $ans"
fi

# ── 2) ask con botones visible + ack ─────────────────────────────────────
echo
echo "→ creando pregunta con botones…"
q2="$(pregunta '{"question":"¿Ves esta pregunta con botones?","options":["Sí","No"],"agent":"'"$AGENT"'"}')"
q2id="${q2%%$'\t'*}"
a_ledger "${q2#*$'\t'}"
echo "→ tocá una opción en Telegram (hasta 120 s)"
ans2="$(espera_respuesta "$q2id" 120)"
if contains "$ans2" '"status":"answered"' && contains "$ans2" '"answered_via":"telegram"'; then
	ok "pregunta con botones respondida: «$(json_get "$ans2" answer.option)» vía telegram"
else
	bad "pregunta con botones: $ans2"
fi
ack="$(api -X POST "$BASE/questions/$q2id/ack")"
if contains "$ack" '"acked":true'; then
	ok "ack registrado"
else
	bad "ack: $ack"
fi

# ── 3) texto libre por reply ─────────────────────────────────────────────
echo
echo "→ creando pregunta de texto libre…"
q3="$(pregunta '{"question":"✍️ Aprieta el botón de texto libre y respondé ESTE mensaje con cualquier giberish.","allow_text":true,"agent":"'"$AGENT"'"}')"
q3id="${q3%%$'\t'*}"
a_ledger "${q3#*$'\t'}"
echo "→ respondé con giberish como reply (hasta 120 s)"
ans3="$(espera_respuesta "$q3id" 120)"
texto="$(json_get "$ans3" answer.text)"
if contains "$ans3" '"status":"answered"' && [ -n "$texto" ]; then
	ok "texto libre recibido: «$texto»"
else
	bad "texto libre: $ans3"
fi

# ── 4) recuperación de tema borrado (la gracia de atc) ───────────────────
#
# La Bot API no permite listar topics, PERO atc regresa el thread_id de cada
# notify: con ese id el gobernador puede borrar el tema por su cuenta, y el
# paso queda 100% determinístico, sin intervención humana. El segundo notify
# con el mismo topic debe regresar con un thread_id NUEVO (atc vio
# "thread not found", recreó el tema y reenvió).
echo
echo "→ primer notify al topic «recuperacion»…"
n1="$(api -X POST "$BASE/notify" \
	-d '{"message":"smoke: este mensaje crea el topic «recuperacion»","topic":"recuperacion","agent":"'"$AGENT"'"}')"
n1_mid="$(json_get "$n1" message_id)"
n1_thread="$(json_get "$n1" thread_id)"
if [ -n "$n1_mid" ] && [ "$n1_mid" -gt 0 ] 2>/dev/null && [ -n "$n1_thread" ]; then
	ok "primer notify al topic «recuperacion» (msg $n1_mid, thread $n1_thread)"
	a_ledger "$n1_mid"
else
	bad "primer notify: $n1"
fi

echo "→ el gobernador borra el topic $n1_thread…"
del_err=""
if ! tg_call "$GOV_BOT_TOKEN" deleteForumTopic \
		"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$n1_thread}" >/dev/null 2>&1; then
	# 400 con id inválido = el tema ya no existía: igual de válido.
	case "${TG_LAST_ERROR:-}" in
	*"TOPIC_ID_INVALID"* | *"thread not found"* | *"topic not found"*) ;;
	*) del_err="${TG_LAST_ERROR:-error desconocido}" ;;
	esac
fi
if [ -n "$del_err" ]; then
	bad "el gobernador no pudo borrar el topic: $del_err"
else
	ok "topic $n1_thread borrado por el gobernador"
	# Telegram puede seguir aceptando mensajes a un tema recién borrado
	# (comportamiento no determinístico observado en la API real): sondeamos
	# hasta que el thread dé 400, con tope de ~30 s.
	probe_ok=""
	for _ in 1 2 3 4 5; do
		sleep 3
		if ! tg_call "$TELEGRAM_BOT_TOKEN" sendMessage \
			"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$n1_thread,\"text\":\"sonda de borrado\"}" \
			>/dev/null 2>&1; then
			case "${TG_LAST_ERROR:-}" in
			*"thread not found"* | *"TOPIC_ID_INVALID"*) probe_ok=1; break ;;
			esac
		fi
	done
	if [ -z "$probe_ok" ]; then
		echo " ⚠ check de recuperación inconclusivo: Telegram sigue aceptando mensajes al"
		echo "   thread borrado $n1_thread (la lógica de recreación está cubierta por el"
		echo "   smoke del mock, donde el borrado sí es determinístico)"
	else
		n2="$(api -X POST "$BASE/notify" \
			-d '{"message":"smoke: si ves esto, el topic «recuperacion» fue recreado","topic":"recuperacion","agent":"'"$AGENT"'"}')"
		n2_mid="$(json_get "$n2" message_id)"
		n2_thread="$(json_get "$n2" thread_id)"
		if [ -n "$n2_mid" ] && [ "$n2_mid" -gt 0 ] 2>/dev/null && [ -n "$n2_thread" ] \
			&& [ "$n2_thread" != "$n1_thread" ]; then
			ok "atc recreó el topic: thread $n1_thread → $n2_thread (msg $n2_mid)"
			a_ledger "$n2_mid"
		elif [ -n "$n2_mid" ] && [ "$n2_mid" -gt 0 ] 2>/dev/null && [ "$n2_thread" = "$n1_thread" ]; then
			bad "el thread_id no cambió ($n2_thread): el topic no se borró de verdad"
		else
			bad "segundo notify: $n2"
		fi
	fi
fi

# ── Limpieza final (todo lo creado se borra al terminar) ─────────────────
if [ "$fail" -eq 0 ]; then
	if [ "${SKIP_CLEANUP:-0}" = 1 ]; then
		echo "== SKIP_CLEANUP=1: el grupo conserva lo creado; corre ./cleanup.sh a mano =="
	else
		echo "== limpiando lo creado (cleanup.sh)… =="
		./cleanup.sh || echo " ⚠ cleanup falló: corre ./cleanup.sh a mano" >&2
	fi
fi

# ── Reporte ──────────────────────────────────────────────────────────────
echo
echo "== resultado: $pass ✔ / $fail ✘ =="
echo "== checks a ojo que quedan para el humano =="
echo " - el formato HTML del notify (negritas, links) se ve bien en el celular"
echo " - los botones se ven completos, en orden, y el sonido/notificación llegó"
echo " - los mensajes del smoke entraron donde debían (General / topic «recuperacion»)"
echo " - el reply de texto libre se asoció a la pregunta correcta en la UI/API"
echo " - el ack cerró la pregunta en la vista del agente (GET /questions ya no la lista como activa)"
if [ "$fail" -eq 0 ]; then
	echo "== smoke real-tg: OK =="
else
	echo "== smoke real-tg: con fallos; revisá arriba y los logs de atc antes de reintentar =="
fi
[ "$fail" -eq 0 ]
