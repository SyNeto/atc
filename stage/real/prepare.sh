#!/usr/bin/env bash
# prepare.sh — deja el grupo de pruebas en estado base para una sesión del
# modo real-tg. Idempotente: correrlo 2× seguidas termina con exactamente UN
# topic vivo (el que crea la última corrida) y un ledger consistente.
#
# Pasos:
#   1. carga el env (stage/real/.env-real por defecto, o ENV_REAL=<ruta>)
#   2. replay del ledger: borra los topics y mensajes registrados; los
#      errores "ya no existe" se ignoran (idempotencia), el resto aborta
#      con mensaje claro (la Bot API no permite listar nada: si un objeto
#      no está en el ledger, es irrecuperable — por eso el ledger nunca se
#      borra con reset, solo se vacía tras un cleanup exitoso)
#   3. unpinAllChatMessages + registra unpinned_at en el ledger
#   4. crea el topic "stage-<timestamp>" y lo registra en el ledger
#   5. imprime el estado final
set -euo pipefail
cd -- "$(dirname -- "$0")"
# shellcheck disable=SC1091
. ./lib.sh

env_real_load "${ENV_REAL:-$PWD/.env-real}" GOV_BOT_TOKEN TELEGRAM_CHAT_ID
# TG_API_BASE tiene prioridad si ya viene del entorno (tests contra el mock).
export TG_API_BASE="${TG_API_BASE:-${ATC_STAGE_TG_BASE:-https://api.telegram.org}}"

if [ -z "${TELEGRAM_BOT_TOKEN:-}" ]; then
	echo "aviso: TELEGRAM_BOT_TOKEN vacío: prepare funciona igual, smoke-real.sh no." >&2
fi

# Errores que significan "el objeto ya no existe": en un replay idempotente
# se ignoran. (deleteForumTopic puede decir "thread/topic not found" según
# versión de la API; deleteMessage dice "message to delete not found".)
IGNORABLE='message to delete not found|thread not found|topic not found'
ya_no_existe() { printf '%s' "$TG_LAST_ERROR" | grep -qiE "$IGNORABLE"; }

echo "== prepare: chat $TELEGRAM_CHAT_ID (Bot API: $TG_API_BASE) =="

# 2) replay del ledger: primero topics, después mensajes
while IFS=$'\t' read -r topic_name topic_id; do
	[ -n "$topic_id" ] || continue
	if tg_call "$GOV_BOT_TOKEN" deleteForumTopic \
		"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$topic_id}"; then
		echo "  topic borrado: $topic_name ($topic_id)"
	elif ya_no_existe; then
		echo "  topic ya no existía: $topic_name ($topic_id)"
	else
		echo "prepare: error borrando el topic $topic_name ($topic_id): $TG_LAST_ERROR" >&2
		exit 1
	fi
done < <(ledger_topics)

while IFS=$'\t' read -r chat_id msg_id; do
	[ -n "$msg_id" ] || continue
	if tg_call "$GOV_BOT_TOKEN" deleteMessage \
		"{\"chat_id\":\"$chat_id\",\"message_id\":$msg_id}"; then
		echo "  mensaje borrado: $chat_id/$msg_id"
	elif ya_no_existe; then
		echo "  mensaje ya no existía: $chat_id/$msg_id"
	else
		echo "prepare: error borrando el mensaje $chat_id/$msg_id: $TG_LAST_ERROR" >&2
		exit 1
	fi
done < <(ledger_messages)

# 3) sin mensajes fijados (si el pin es del topic del stage anterior, con
#    esto queda cubierto; unpinAllChatMessages del grupo entero es idempotente)
tg_call "$GOV_BOT_TOKEN" unpinAllChatMessages "{\"chat_id\":\"$TELEGRAM_CHAT_ID\"}" >/dev/null
ledger_set unpinned_at "$(date -u +%Y-%m-%dT%H:%M:%SZ)"

# 4) topic del stage de esta sesión
stage_topic_name="stage-$(date +%Y-%m-%dT%H%M)"
topic_json="$(tg_call "$GOV_BOT_TOKEN" createForumTopic \
	"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"name\":\"$stage_topic_name\"}")"
stage_topic_id="$(json_get "$topic_json" message_thread_id)"
if [ -z "$stage_topic_id" ]; then
	echo "prepare: createForumTopic no devolvió message_thread_id: $topic_json" >&2
	exit 1
fi
ledger_add_topic "$stage_topic_name" "$stage_topic_id"

# 5) estado final
echo "== estado final =="
echo " topic del stage: $stage_topic_name ($stage_topic_id)"
echo " ledger: $(ledger_topics | wc -l) topics registrados, $(ledger_messages | wc -l) mensajes, unpinned_at=$(json_get "$(cat "$LEDGER_FILE")" unpinned_at)"
echo " (los entries previos del ledger quedan aunque su objeto ya no exista;"
echo "  cleanup los reprocesa sin problema)"
