#!/usr/bin/env bash
# Sincroniza el repo a ~/services/agent-notify en un host con Docker (vía SSH) y
# (re)levanta el servicio. Nunca copia .env: ese archivo vive solo en el host.
#   ./scripts/deploy.sh <host-ssh>        (o DEPLOY_HOST=<host-ssh> ./scripts/deploy.sh)
set -euo pipefail
host="${1:-${DEPLOY_HOST:-}}"
[[ -n "$host" ]] || { echo "uso: $0 <host-ssh>  (o define DEPLOY_HOST)" >&2; exit 2; }
dest="services/agent-notify"
cd "$(dirname "$0")/.."
version=$(git describe --always --dirty 2>/dev/null || echo dev)

ssh -o BatchMode=yes "$host" "mkdir -p ~/$dest"
rsync -az --delete --exclude .git --exclude .env --exclude bin ./ "$host:~/$dest/"
ssh -o BatchMode=yes "$host" "cd ~/$dest && \
  if [ ! -f .env ]; then echo 'Falta ~/$dest/.env: cp .env.example .env && chmod 600 .env, llénalo y vuelve a correr.'; exit 1; fi; \
  chmod 600 .env && VERSION=$version docker compose up -d --build && docker compose ps"
