#!/usr/bin/env bash
# Levanta el stage de pruebas.
#
#   up.sh          modo mock (default): genera stage/.env si falta, construye
#                  las imágenes y espera a que /healthz responda.
#   up.sh --real   modo real: exige stage/real/.env-real completo, valida AMBOS
#                  bots con getMe contra la Bot API real y levanta atc solo
#                  (sin telegrammock, perfil "mock" inactivo).
#
# Mecánica compose (probada con compose v2): el mismo archivo de variables
# alimenta dos cosas distintas — la interpolación del compose.yaml (necesaria
# para ATC_STAGE_TG_BASE → TELEGRAM_API_BASE) y el env_file del contenedor.
# En modo real up.sh pasa `--env-file real/.env-real` (interpolación; con eso
# compose deja de leer el .env default) y exporta ATC_STAGE_ENV_FILE, que el
# compose.yaml interpola en su env_file. Así ambos salen de real/.env-real y
# no hace falta duplicar el archivo. En mock no se pasa nada: compose lee
# stage/.env para ambas cosas, como siempre.
#
# Ver docs/stage.md.
set -euo pipefail
cd "$(dirname "$0")"

REAL=0
for arg in "$@"; do
	case $arg in
	--real) REAL=1 ;;
	*)
		echo "uso: $0 [--real]" >&2
		exit 2
		;;
	esac
done

if [ "$REAL" = 1 ]; then
	REAL_ENV="real/.env-real"
	if [ ! -f "$REAL_ENV" ]; then
		echo "stage: modo real: falta stage/$REAL_ENV (chmod 600, en .gitignore)." >&2
		echo "  Crealo con las variables del contrato (docs/plans/real-tg-delegacion.md):" >&2
		echo "  TELEGRAM_BOT_TOKEN, GOV_BOT_TOKEN, TELEGRAM_CHAT_ID," >&2
		echo "  TELEGRAM_ALLOWED_USER_IDS, ATC_API_TOKEN, ATC_STAGE_TG_BASE" >&2
		exit 1
	fi
	# shellcheck disable=SC1090
	set -a
	# shellcheck disable=SC1090
	. "./$REAL_ENV"
	set +a
	FALTAN=""
	for k in TELEGRAM_BOT_TOKEN GOV_BOT_TOKEN TELEGRAM_CHAT_ID \
		TELEGRAM_ALLOWED_USER_IDS ATC_API_TOKEN ATC_STAGE_TG_BASE; do
		if [ -z "${!k:-}" ]; then
			FALTAN="$FALTAN $k"
		fi
	done
	if [ -n "$FALTAN" ]; then
		echo "stage: stage/$REAL_ENV no define:$FALTAN; completalo antes de --real" >&2
		exit 1
	fi

	# Valida ambos bots con getMe ANTES de levantar nada: si un token no
	# responde ok, aborta sin tocar el stage. Los errores de curl no se
	# imprimen tal cual (podrían incluir el token en la URL).
	validate_bot() {
		local name=$1 token=$2 resp code
		code=0
		resp=$(curl -sS --max-time 15 "$ATC_STAGE_TG_BASE/bot$token/getMe" 2>&1) || code=1
		if [ "$code" = 1 ]; then
			echo "stage: no se pudo contactar $ATC_STAGE_TG_BASE para validar $name; aborto" >&2
			exit 1
		fi
		if ! grep -q '"ok":true' <<<"$resp"; then
			echo "stage: getMe de $name no respondió ok; revisa su token en stage/$REAL_ENV" >&2
			echo "  respuesta: $resp" >&2
			exit 1
		fi
	}
	validate_bot "TELEGRAM_BOT_TOKEN (SUT)" "$TELEGRAM_BOT_TOKEN"
	validate_bot "GOV_BOT_TOKEN (gobernador)" "$GOV_BOT_TOKEN"

	ENV_ARGS=(--env-file "$REAL_ENV")
	PROFILE_ARGS=()
	export ATC_STAGE_ENV_FILE="$REAL_ENV"
	LOG_HINT="docker compose -f $PWD/compose.yaml --env-file $PWD/$REAL_ENV logs atc"
else
	if [ ! -f .env ]; then
		cp env.example .env
		sed -i "s/^ATC_API_TOKEN=$/ATC_API_TOKEN=$(openssl rand -hex 32)/" .env
		chmod 600 .env
		echo "stage: generé stage/.env con un ATC_API_TOKEN de prueba nuevo"
	fi
	ENV_ARGS=()
	PROFILE_ARGS=(--profile mock)
	LOG_HINT="docker compose -f $PWD/compose.yaml logs atc telegrammock"
fi

docker compose -f compose.yaml "${ENV_ARGS[@]}" "${PROFILE_ARGS[@]}" up -d --build

PORT="${ATC_STAGE_PORT:-8877}"
MOCKPORT="${MOCK_ADMIN_PORT:-8899}"
echo "stage: esperando healthz (atc :$PORT)..."
for _ in $(seq 1 60); do
	if curl -sf "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then
		HOST=$(hostname -s)
		echo "stage arriba:"
		echo "  atc    http://${HOST}.local:$PORT   (healthz local: http://127.0.0.1:$PORT/healthz)"
		if [ "$REAL" = 1 ]; then
			echo "  modo real: atc habla con $ATC_STAGE_TG_BASE (bots de prueba)"
		else
			echo "  mock   http://127.0.0.1:$MOCKPORT/admin/calls"
		fi
		exit 0
	fi
	sleep 1
done

echo "stage: no respondió healthz en 60 s; revisa los logs:" >&2
echo "  $LOG_HINT" >&2
exit 1
