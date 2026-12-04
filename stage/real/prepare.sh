#!/usr/bin/env bash
# prepare.sh — deja el grupo de pruebas listo para una sesión del modo
# real-tg, con el mínimo ruido posible. Idempotente.
#
# Filosofía: TODO el borrado lo hace cleanup.sh al final de la sesión.
# prepare solo se asegura de que exista UN topic de stage vivo:
#   1. carga el env (stage/real/.env-real por defecto, o ENV_REAL=<ruta>)
#   2. revisa los topics del ledger: los que siguen vivos se conservan
#      (sondeo con close→reopen, que no deja efectos); los muertos se
#      quitan del ledger
#   3. si no quedó ninguno vivo, crea "stage-<timestamp>" y lo registra
#   4. imprime el estado final
#
# Los mensajes y topics creados por el smoke se purgan SOLO con cleanup.sh;
# si una sesión quedó a medias, sus restos sobreviven hasta el próximo
# cleanup (intencional: menos churn en el grupo).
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

# Errores que significan "el objeto ya no existe". (deleteForumTopic puede
# decir "thread/topic not found" o TOPIC_ID_INVALID según el caso.)
IGNORABLE='message to delete not found|thread not found|topic not found|TOPIC_ID_INVALID'
ya_no_existe() { printf '%s' "$TG_LAST_ERROR" | grep -qiE "$IGNORABLE"; }

echo "== prepare: chat $TELEGRAM_CHAT_ID (Bot API: $TG_API_BASE) =="

# 2) topics vivos del ledger: sondeo close→reopen (sin efectos netos)
vivos=0
limpio=""
while IFS=$'\t' read -r topic_name topic_id; do
	[ -n "$topic_id" ] || continue
	if tg_call "$GOV_BOT_TOKEN" closeForumTopic \
		"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$topic_id}" >/dev/null 2>&1; then
		# vive: lo reabrimos y lo conservamos
		tg_call "$GOV_BOT_TOKEN" reopenForumTopic \
			"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"message_thread_id\":$topic_id}" >/dev/null
		vivos=$((vivos + 1))
		limpio+="$topic_name"$'\t'"$topic_id"$'\n'
		echo "  topic vivo, se conserva: $topic_name ($topic_id)"
	elif ya_no_existe; then
		echo "  topic muerto, fuera del ledger: $topic_name ($topic_id)"
	else
		echo "prepare: error sondeando el topic $topic_name ($topic_id): $TG_LAST_ERROR" >&2
		exit 1
	fi
done < <(ledger_topics)
if [ -n "$limpio" ]; then
	# reescribe el ledger con solo los topics vivos (mensajes y resto intactos);
	# la lista pasa por argv porque el stdin es del heredoc
	flock "$LEDGER_FILE.lock" python3 - "$LEDGER_FILE" "$limpio" << 'PYEOF'
import json, os, sys, tempfile
ruta, vivos = sys.argv[1], sys.argv[2]
with open(ruta) as f:
    led = json.load(f)
led["topics"] = [{"name": n, "id": int(i)} for n, i in
                 (l.split("\t") for l in vivos.splitlines() if l)]
tmp = tempfile.NamedTemporaryFile(mode="w", dir=os.path.dirname(ruta) or ".", delete=False)
json.dump(led, tmp)
tmp.close()
os.replace(tmp.name, ruta)
PYEOF
fi

# 3) topic del stage solo si no quedó ninguno vivo
if [ "$vivos" -eq 0 ]; then
	stage_topic_name="stage-$(date +%Y-%m-%dT%H%M)"
	topic_json="$(tg_call "$GOV_BOT_TOKEN" createForumTopic \
		"{\"chat_id\":\"$TELEGRAM_CHAT_ID\",\"name\":\"$stage_topic_name\"}")"
	stage_topic_id="$(json_get "$topic_json" message_thread_id)"
	if [ -z "$stage_topic_id" ]; then
		echo "prepare: createForumTopic no devolvió message_thread_id: $topic_json" >&2
		exit 1
	fi
	ledger_add_topic "$stage_topic_name" "$stage_topic_id"
	echo "  topic nuevo creado: $stage_topic_name ($stage_topic_id)"
else
	stage_topic_name="$(ledger_topics | head -1 | cut -f1)"
	stage_topic_id="$(ledger_topics | head -1 | cut -f2)"
fi

# 4) estado final
echo "== estado final =="
echo " topic del stage: $stage_topic_name ($stage_topic_id)"
echo " ledger: $(ledger_topics | wc -l) topics, $(ledger_messages | wc -l) mensajes registrados"
echo " (el purgado de topics y mensajes es tarea de cleanup.sh, al final)"
