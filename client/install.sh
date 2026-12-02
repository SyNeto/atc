#!/usr/bin/env bash
# Instala tg-notify y el hook de Claude Code en ~/.local/bin y crea la config.
#   ./client/install.sh [NOTIFY_URL]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
url="${1:-http://bazzite.local:8787}"
conf_dir="${XDG_CONFIG_HOME:-$HOME/.config}/agent-notify"

mkdir -p "$HOME/.local/bin" "$conf_dir"
install -m 755 "$here/tg-notify" "$HOME/.local/bin/tg-notify"
install -m 755 "$here/tg-ask" "$HOME/.local/bin/tg-ask"
install -m 755 "$here/hooks/claude-notification.sh" "$HOME/.local/bin/agent-notify-claude-hook"

if [[ ! -f "$conf_dir/env" ]]; then
  umask 077
  printf 'NOTIFY_URL=%s\nNOTIFY_API_TOKEN=\n' "$url" >"$conf_dir/env"
  echo "Creado $conf_dir/env (chmod 600). Pon ahí NOTIFY_API_TOKEN."
else
  echo "$conf_dir/env ya existe; no lo toco."
fi
command -v jq >/dev/null || echo "AVISO: instala jq (brew install jq)."
echo "Listo: $(command -v tg-notify || echo "$HOME/.local/bin/tg-notify")"
