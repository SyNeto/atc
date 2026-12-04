#!/usr/bin/env bash
# lib.sh — helpers del bot gobernador para el modo real-tg del stage.
#
# Es un archivo sourceable (no lo ejecutes directo). No setea opciones del
# shell: quien lo sourcea decide (normalmente `set -euo pipefail`) y todas
# las funciones son seguras bajo esas opciones.
#
# Contenido:
#   tg_call <token> <método> <json_params>  — llamada a la Bot API.
#   json_get <json> <ruta.con.puntos>       — extrae un valor de un JSON.
#   env_real_load <ruta> <VAR...>           — carga el .env-real y exige vars.
#   ledger_add_topic / ledger_add_message / ledger_set /
#   ledger_topics / ledger_messages / ledger_clear — ledger JSON con lock.
#
# Variables que publica:
#   TG_API_BASE     base de la Bot API (default https://api.telegram.org);
#                   sobreescríbela por entorno para correr contra el mock.
#   LEDGER_FILE     ruta del ledger (default: ledger.json junto a este lib).
#   TG_LAST_ERROR   descripción del último error de tg_call (vacío si ok).
#                   OJO: solo queda seteada con la invocación DIRECTA
#                   (tg_call …; if tg_call …). Si capturás la salida con
#                   $(), el subshell se la queda.

TG_LAST_ERROR=""

# ── Bot API ──────────────────────────────────────────────────────────────

# tg_call <token> <método> <json_params>
# POST a ${TG_API_BASE}/bot<token>/<método>. Sale 1 si HTTP != 200 o
# ok != true (el mensaje de error va por stderr y queda en TG_LAST_ERROR);
# en éxito imprime el "result" de la respuesta por stdout.
# El token nunca aparece en los errores: curl corre sin -S a propósito.
# Con TG_QUIET=1 no imprime nada por stderr (para quien ya clasifica el
# error con TG_LAST_ERROR, como el replay de cleanup.sh).
tg_call() {
	if [ $# -ne 3 ]; then
		echo "tg_call: uso: tg_call <token> <método> <json_params>" >&2
		return 2
	fi
	local token="$1" method="$2" params="$3"
	local base="${TG_API_BASE:-https://api.telegram.org}"
	local nl=$'\n' raw http_code body out kind
	if ! raw="$(curl -s -H 'Content-Type: application/json' \
		--data "$params" "$base/bot$token/$method" -w "$nl%{http_code}")"; then
		TG_LAST_ERROR="fallo de red (sin respuesta HTTP)"
		[ "${TG_QUIET:-0}" = 1 ] || echo "tg_call $method: $TG_LAST_ERROR" >&2
		return 1
	fi
	http_code="${raw##*"$nl"}"
	body="${raw%"$nl"*}"
	if ! out="$(printf '%s' "$body" | _tg_parse "$method")"; then
		TG_LAST_ERROR="fallo al interpretar la respuesta"
		[ "${TG_QUIET:-0}" = 1 ] || echo "tg_call $method: $TG_LAST_ERROR" >&2
		return 1
	fi
	kind="${out%%$'\t'*}"
	out="${out#*$'\t'}"
	if [ "$kind" = "ERROR" ]; then
		TG_LAST_ERROR="$out"
		[ "${TG_QUIET:-0}" = 1 ] || echo "tg_call $method: $out" >&2
		return 1
	fi
	if [ "$http_code" != "200" ]; then
		TG_LAST_ERROR="HTTP $http_code con ok=true (inesperado)"
		echo "tg_call $method: $TG_LAST_ERROR" >&2
		return 1
	fi
	TG_LAST_ERROR=""
	printf '%s\n' "$out"
}

# _tg_parse <método> — interna. Lee el body por stdin y escribe una sola
# línea: "RESULT\t<result-json>" o "ERROR\t<descripción>". Nunca falla
# (el resultado es la clasificación); solo falla si el pipe se rompe.
# OJO: el script de python va con -c (no con heredoc) porque el heredoc
# pisaría el stdin del pipe: json.load lee el body por stdin.
_tg_parse() {
	python3 -c '
import json, sys

method = sys.argv[1]
try:
    d = json.load(sys.stdin)
except Exception:
    sys.stdout.write("ERROR\tla respuesta no es JSON válido")
    raise SystemExit(0)
if d.get("ok") is True:
    sys.stdout.write("RESULT\t" + json.dumps(d.get("result"), ensure_ascii=False))
else:
    desc = str(d.get("description") or "ok=false (sin description)")
    sys.stdout.write("ERROR\t" + desc)
' "$1"
}

# json_get <json> <ruta.con.puntos> — imprime el valor (str/int); si la ruta
# no existe o el JSON es inválido imprime vacío y avisa por stderr (no
# aborta: los callers del smoke deciden qué hacer con el vacío).
# Los bools se imprimen como True/False de Python (no lo uses para bools:
# para eso, matcheá el JSON crudo con grep).
json_get() {
	printf '%s' "$1" | python3 -c '
import json, sys

try:
    d = json.load(sys.stdin)
except Exception:
    print(f"json_get: JSON inválido para la ruta «{sys.argv[1]}»", file=sys.stderr)
    raise SystemExit(0)
for k in sys.argv[1].split("."):
    if not isinstance(d, dict) or k not in d:
        print(f"json_get: ruta «{sys.argv[1]}» no encontrada", file=sys.stderr)
        raise SystemExit(0)
    d = d[k]
print(d if d is not None else "")
' "$2"
}

# ── Carga del .env-real ──────────────────────────────────────────────────

# env_real_load <ruta> [<VAR>...] — sourcea el archivo (exportando lo que
# define) y falla si no existe o si alguna VAR requerida quedó vacía.
env_real_load() {
	local ruta="$1"
	shift || true
	if [ ! -f "$ruta" ]; then
		echo "env_real_load: no existe $ruta" >&2
		echo "  copialo desde stage/real/env.real.example, llenalo y dale chmod 600" >&2
		return 1
	fi
	set -a
	# shellcheck disable=SC1090
	. "$ruta"
	set +a
	local var
	for var in "$@"; do
		if [ -z "${!var:-}" ]; then
			echo "env_real_load: $var vacío o ausente en $ruta" >&2
			return 1
		fi
	done
}

# ── Ledger (stage/real/ledger.json, gitignored) ──────────────────────────
#
# Esquema congelado (docs/plans/real-tg-delegacion.md):
#   {"version":1,
#    "topics":[{"name":"stage-2026-12-04T2030","id":42}],
#    "messages":[{"chat_id":"-100…","message_id":101}],
#    "unpinned_at":"2026-12-04T20:30:00Z"}
#
# Decisión de implementación: la manipulación es con python3 (verificado
# disponible en lab02 con `ssh lab02 'command -v python3 jq'`; jq también
# existe pero python3 es el parser principal). La atomicidad va con flock
# (util-linux) sobre un archivo de lock lateral; el ledger nunca se borra:
# ledger_clear lo resetea al JSON base con arrays vacíos.
#
# Los lectores (ledger_topics / ledger_messages) imprimen TSV:
#   topics:   <name>\t<id>
#   messages: <chat_id>\t<message_id>

LEDGER_FILE="${LEDGER_FILE:-$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/ledger.json}"
LEDGER_LOCK="${LEDGER_FILE}.lock"

_ledger_py() { # <op> <args...> — interna: lock exclusivo para escrituras
	local op="$1"
	shift
	# Las escrituras van bajo flock y son atómicas (write tmp + os.replace),
	# así que las lecturas no necesitan lock: ven siempre un JSON completo
	# (y no dejan un .lock tirado en un uso read-only).
	case "$op" in
		add_topic | add_message | set | clear)
			mkdir -p -- "$(dirname -- "$LEDGER_FILE")"
			{
				flock -x 9
				_ledger_py_run "$op" "$@"
			} 9>"$LEDGER_LOCK"
			;;
		*)
			_ledger_py_run "$op" "$@"
			;;
	esac
}

_ledger_py_run() { # <op> <args...> — interna: el motor python del ledger
	local op="$1"
	shift
	python3 - "$LEDGER_FILE" "$op" "$@" <<'PY'
import json, os, sys

path, op, *args = sys.argv[1:]
BASE = {"version": 1, "topics": [], "messages": [], "unpinned_at": ""}


def load():
    d = {}
    if os.path.exists(path):
        try:
            with open(path, encoding="utf-8") as f:
                d = json.load(f)
        except Exception:
            d = {}  # ledger corrupto: se re-crea en el estado base
    if not isinstance(d, dict):
        d = {}
    for k, v in BASE.items():
        d.setdefault(k, json.loads(json.dumps(v)))
    return d


def save(d):
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(d, f, ensure_ascii=False, separators=(",", ": "))
        f.write("\n")
    os.replace(tmp, path)


def to_int(v, what):
    try:
        return int(v)
    except (TypeError, ValueError):
        print(f"ledger {op}: {what} no es un entero: {v!r}", file=sys.stderr)
        raise SystemExit(2)


d = load()
if op == "add_topic":
    if len(args) != 2:
        print("uso: ledger_add_topic <name> <id>", file=sys.stderr); raise SystemExit(2)
    d["topics"].append({"name": args[0], "id": to_int(args[1], "id")})
    save(d)
elif op == "add_message":
    if len(args) != 2:
        print("uso: ledger_add_message <chat_id> <message_id>", file=sys.stderr); raise SystemExit(2)
    d["messages"].append({"chat_id": str(args[0]), "message_id": to_int(args[1], "message_id")})
    save(d)
elif op == "set":
    if len(args) != 2:
        print("uso: ledger_set <clave> <valor>", file=sys.stderr); raise SystemExit(2)
    key, val = args
    if key not in BASE:
        print(f"ledger_set: clave fuera del esquema congelado: {key}", file=sys.stderr)
        raise SystemExit(2)
    d[key] = str(val)
    save(d)
elif op == "topics":
    for t in d["topics"]:
        print(f"{t['name']}\t{t['id']}")
elif op == "messages":
    for m in d["messages"]:
        print(f"{m['chat_id']}\t{m['message_id']}")
elif op == "clear":
    save(dict(BASE))
else:
    print(f"ledger: operación desconocida: {op}", file=sys.stderr)
    raise SystemExit(2)
PY
}

ledger_add_topic() { _ledger_py add_topic "$1" "$2"; }
ledger_add_message() { _ledger_py add_message "$1" "$2"; }
ledger_set() { _ledger_py set "$1" "$2"; }
ledger_topics() { _ledger_py topics; }
ledger_messages() { _ledger_py messages; }
ledger_clear() { _ledger_py clear; }
