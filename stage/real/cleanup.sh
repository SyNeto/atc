#!/usr/bin/env bash
# cleanup.sh — limpieza del grupo de pruebas al cerrar una sesión real-tg:
# replay INVERSO del ledger (borra los topics y mensajes registrados, el
# último creado primero), unpinAllChatMessages y ledger vacío al final.
# Idempotente: la segunda corrida no encuentra nada → exit 0.
#
# El ledger nunca se borra con reset: solo se vacía acá, tras un cleanup
# exitoso (los huérfanos del API son imposibles de descubrir después).
set -euo pipefail
cd -- "$(dirname -- "$0")"
# shellcheck disable=SC1091
. ./lib.sh

env_real_load "${ENV_REAL:-$PWD/.env-real}" GOV_BOT_TOKEN TELEGRAM_CHAT_ID
export TG_API_BASE="${TG_API_BASE:-${ATC_STAGE_TG_BASE:-https://api.telegram.org}}"

# Errores "el objeto ya no existe": idempotencia (2ª corrida, o objetos
# borrados a mano); cualquier otro error aborta con mensaje claro.
IGNORABLE='message to delete not found|thread not found|topic not found'
ya_no_existe() { printf '%s' "$TG_LAST_ERROR" | grep -qiE "$IGNORABLE"; }

echo "== cleanup: chat $TELEGRAM_CHAT_ID (Bot API: $TG_API_BASE) =="

# El ledger es append-only: el replay inverso borra último-creado-primero.
mapfile -t topics < <(ledger_topics)
for ((i = ${#topics[@]} - 1; i >= 0; i--)); do
	IFS=$'\t' read -r topic_name topic_id <<<"${topics[$i]}"
	if TG_QUIET=1 tg_call "$GOV_BOT_TOKEN" deleteForumTopic \
		"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$topic_id}"; then
		echo "  topic borrado: $topic_name ($topic_id)"
	elif ya_no_existe; then
		echo "  topic ya no existía: $topic_name ($topic_id)"
	else
		echo "cleanup: error borrando el topic $topic_name ($topic_id): $TG_LAST_ERROR" >&2
		exit 1
	fi
done

mapfile -t msgs < <(ledger_messages)
for ((i = ${#msgs[@]} - 1; i >= 0; i--)); do
	IFS=$'\t' read -r chat_id msg_id <<<"${msgs[$i]}"
	if TG_QUIET=1 tg_call "$GOV_BOT_TOKEN" deleteMessage \
		"{\"chat_id\":\"$chat_id\",\"message_id\":$msg_id}"; then
		echo "  mensaje borrado: $chat_id/$msg_id"
	elif ya_no_existe; then
		echo "  mensaje ya no existía: $chat_id/$msg_id"
	else
		echo "cleanup: error borrando el mensaje $chat_id/$msg_id: $TG_LAST_ERROR" >&2
		exit 1
	fi
done

tg_call "$GOV_BOT_TOKEN" unpinAllChatMessages "{\"chat_id\":\"$TELEGRAM_CHAT_ID\"}" >/dev/null

ledger_clear
echo "== listo: grupo limpio y ledger vacío =="
