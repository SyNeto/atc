#!/usr/bin/env bash
# Sincroniza el repo a ~/services/agent-notify en el box y (re)levanta el servicio.
# Nunca copia .env: ese archivo vive solo en el box y lo crea el usuario.
#   ./scripts/deploy.sh [host]
set -euo pipefail
host="${1:-agents-box}"
dest="services/agent-notify"
cd "$(dirname "$0")/.."
version=$(git describe --always --dirty 2>/dev/null || echo dev)

ssh -o BatchMode=yes "$host" "mkdir -p ~/$dest"
rsync -az --delete --exclude .git --exclude .env --exclude bin ./ "$host:~/$dest/"
ssh -o BatchMode=yes "$host" "cd ~/$dest && \
  if [ ! -f .env ]; then echo 'Falta ~/$dest/.env: cp .env.example .env && chmod 600 .env, llénalo y vuelve a correr.'; exit 1; fi; \
  chmod 600 .env && VERSION=$version docker compose up -d --build && docker compose ps"
