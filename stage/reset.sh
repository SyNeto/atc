#!/usr/bin/env bash
# Baja el stage y borra su estado (contenedores, red y volumen atc_stage_data).
# Deja stage/.env; bórralo si quieres un ATC_API_TOKEN nuevo en el próximo up.
set -euo pipefail
cd "$(dirname "$0")"

docker compose -f compose.yaml down -v --remove-orphans
echo "stage: limpio"
