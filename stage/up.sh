#!/usr/bin/env bash
# Levanta el stage de pruebas: genera stage/.env si falta, construye las
# imágenes y espera a que /healthz responda. Ver docs/stage.md.
set -euo pipefail
cd "$(dirname "$0")"

PORT="${ATC_STAGE_PORT:-8877}"
MOCKPORT="${MOCK_ADMIN_PORT:-8899}"

if [ ! -f .env ]; then
	cp env.example .env
	sed -i "s/^ATC_API_TOKEN=$/ATC_API_TOKEN=$(openssl rand -hex 32)/" .env
	chmod 600 .env
	echo "stage: generé stage/.env con un ATC_API_TOKEN de prueba nuevo"
fi

docker compose -f compose.yaml up -d --build

echo "stage: esperando healthz (atc :$PORT, mock :$MOCKPORT)..."
for _ in $(seq 1 60); do
	if curl -sf "http://127.0.0.1:$PORT/healthz" >/dev/null 2>&1; then
		HOST=$(hostname -s)
		echo "stage arriba:"
		echo "  atc    http://${HOST}.local:$PORT   (healthz local: http://127.0.0.1:$PORT/healthz)"
		echo "  mock   http://127.0.0.1:$MOCKPORT/admin/calls"
		exit 0
	fi
	sleep 1
done

echo "stage: no respondió healthz en 60 s; revisa los logs:" >&2
echo "  docker compose -f $PWD/compose.yaml logs atc telegrammock" >&2
exit 1
