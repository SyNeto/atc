#!/usr/bin/env bash
# Baja el stage y borra su estado (contenedores, red y volumen atc_stage_data).
# Con --real, antes ejecuta stage/real/cleanup.sh (limpieza determinística de
# los temas/mensajes reales según el ledger) si existe; si no, avisa y baja
# igual. Deja stage/.env; bórralo si quieres un ATC_API_TOKEN nuevo en el
# próximo up.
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
	if [ -f real/cleanup.sh ]; then
		./real/cleanup.sh
	else
		echo "stage: cleanup.sh aún no existe; saltando limpieza de modo real"
	fi
fi

# --profile mock: down solo actúa sobre servicios de perfiles activos; así el
# contenedor del mock se quita aunque el último up haya sido --real (y si el
# mock no existe, down lo ignora sin quejarse).
docker compose -f compose.yaml --profile mock down -v --remove-orphans
echo "stage: limpio"
