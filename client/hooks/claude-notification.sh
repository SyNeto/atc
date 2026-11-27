#!/usr/bin/env bash
# Hook "Notification" de Claude Code: avisa cuando una sesión espera permiso o input.
# Lee el JSON del hook por stdin (message, cwd, session_id, …). Siempre sale con 0.
set -uo pipefail
input=$(cat)
command -v jq >/dev/null 2>&1 || exit 0

msg=$(jq -r '.message // "Claude Code espera tu respuesta"' <<<"$input")
cwd=$(jq -r '.cwd // empty' <<<"$input")
sid=$(jq -r '.session_id // empty' <<<"$input")

project=""
if [[ -n "$cwd" && -d "$cwd" ]]; then
  top=$(git -C "$cwd" rev-parse --show-toplevel 2>/dev/null) && project=$(basename "$top") || project=$(basename "$cwd")
fi

text="$msg"
[[ -n "$cwd" ]] && text+=$'\n'"📁 $cwd"
[[ -n "$sid" ]] && text+=$'\n'"🆔 ${sid:0:8}"

TG=$(command -v tg-notify || echo "$HOME/.local/bin/tg-notify")
"$TG" -s waiting -a claude-code ${project:+-p "$project"} -t "Esperando input" "$text" || true
exit 0
