# agent-notify

Servicio HTTP en Go que corre en Docker en el box del lab (`bazzite`, Bazzite-dx). Los agentes (Claude Code, opencode, Kiro) lo usan para avisar por Telegram al grupo **SyNeto Lab** (bot `@syneto_lab_bot`) cuando terminan una tarea, se bloquean o esperan permiso.

Solo envía mensajes (outbound a `api.telegram.org`). No usa webhook ni expone nada a internet. Escucha en la red del lab, en `http://bazzite.local:8787`.

Autor: Ernesto Jiménez Villaseñor - Innovación

## Arquitectura

```
agentes (Mac, LAN) ──HTTP+Bearer──▶ :8787 ┬─ POST /notify ─┐
                                          ├─ /mcp (tool) ──┼─▶ notify.Service ─▶ telegram.Client ─▶ api.telegram.org
                                          └─ GET /healthz  │        │
                                                           │        └─ store: /data/topics.json (volumen)
```

| Paquete | Responsabilidad |
|---|---|
| `cmd/agent-notify` | Subcomandos `serve` (default), `whoami`, `healthcheck` y `version` |
| `internal/config` | Lee y valida el entorno |
| `internal/telegram` | Cliente mínimo de la Bot API: reintentos, errores tipados y **redacción del token** |
| `internal/store` | Mapa topic → `message_thread_id` en JSON, con escritura atómica |
| `internal/notify` | Validación, formato HTML, truncado y temas. `Service.Notify` es la única salida a Telegram y regresa el `message_id` |
| `internal/httpapi` | `/healthz`, `/notify` y la auth Bearer, que también protege `/mcp` |
| `internal/mcpserver` | Tool MCP `notify` con el SDK oficial `go-sdk` v1.8.0, en modo streamable HTTP stateless |

Detalles que conviene conocer:
- **El token del bot va en la URL** (`/bot<TOKEN>/…`), y `net/http` lo incluye en sus errores. Todo error del cliente pasa por `redact`, y un test verifica que el token no se filtre.
- **Truncado:** el límite de 4096 se mide como lo mide Telegram, en unidades UTF-16 del texto visible. Se recorta el texto crudo *antes* de escaparlo, para no partir entidades como `&amp;`.
- **Temas:** un mutex evita crear temas duplicados cuando llegan mensajes concurrentes. Si Telegram responde `message thread not found`, se borra la entrada, se recrea el tema y se reintenta una vez.
- **Reintentos:** en 429 se espera `retry_after`. En 5xx o error de red se usa backoff exponencial (0.5 s, 1 s). Máximo 3 intentos. En un 400 con `migrate_to_chat_id` se registra un warning con el nuevo id y no se reintenta.
- **MCP stateless:** reiniciar el contenedor no rompe las sesiones de los agentes.

## Despliegue en el box

Requisitos: Docker y estar en el grupo `docker`. En el box ambos ya están listos.

```bash
# 1. Desde la Mac: copia el repo a ~/services/agent-notify. La primera vez falla
#    porque aún no existe el .env; es lo esperado.
./scripts/deploy.sh

# 2. En el box: crea el .env (nunca sale del box)
ssh agents-box
cd ~/services/agent-notify
cp .env.example .env && chmod 600 .env
# edita .env: pon TELEGRAM_BOT_TOKEN y NOTIFY_API_TOKEN (openssl rand -hex 32)

# 3. Obtén el chat_id: menciona a @syneto_lab_bot en el grupo y luego corre
docker compose run --rm agent-notify whoami
# copia el CHAT_ID que empieza con -100 a TELEGRAM_CHAT_ID en .env

# 4. Levanta el servicio
docker compose up -d --build
docker compose logs -f
```

Para actualizar después, basta con `./scripts/deploy.sh` desde la Mac. El script usa rsync con `--exclude .env`, así que nunca toca el `.env` del box.

El servicio reinicia solo tras un reboot gracias a `restart: unless-stopped`, porque el servicio `docker` está habilitado. La imagen es `distroless/static:nonroot` (unos 20 MB), corre como usuario 65532 con filesystem `read_only` y `cap_drop: ALL`, y tiene un `HEALTHCHECK` que consulta `/healthz`.

> **Red:** el puerto se publica en `0.0.0.0:8787`. firewalld **no** filtra los puertos que publica Docker, así que la protección es el bearer token y que el router no reenvíe el 8787. El box anuncia `bazzite.local` por mDNS, por lo que no hace falta una IP fija. Los contenedores que corren *en el box* no resuelven `.local`; desde ahí usa `http://host.docker.internal:8787` con `extra_hosts: ["host.docker.internal:host-gateway"]`.

## API

Todas las rutas, salvo `/healthz`, requieren `Authorization: Bearer $NOTIFY_API_TOKEN`. Si falta o es incorrecto, responden 401.

```bash
curl -s -H "Authorization: Bearer $NOTIFY_API_TOKEN" \
  -d '{"message":"hola","status":"success"}' http://bazzite.local:8787/notify
# {"message_id":42,"ok":true}
```

| Campo | Tipo | Notas |
|---|---|---|
| `message` | string | Requerido |
| `title` | string | Se muestra en negritas |
| `status` | `success` \| `error` \| `info` \| `waiting` | Default `info`. Emoji: ✅ ❌ ℹ️ ⏳ |
| `agent`, `project`, `host` | string | Se muestran en cursiva: `agent · project · host` |
| `topic` | string | Tema del grupo; se crea si no existe. Vacío o `General` manda al tema General |
| `silent` | bool | Envía con `disable_notification` |

Errores: 400 por validación, 401 por auth, 502 si Telegram falla. El token nunca aparece en el detalle.

## Cliente `tg-notify`

```bash
./client/install.sh                   # instala en ~/.local/bin y crea ~/.config/agent-notify/env (600)
$EDITOR ~/.config/agent-notify/env    # NOTIFY_URL=http://bazzite.local:8787 y NOTIFY_API_TOKEN=…

tg-notify -s success -t "Prueba" "desde CLI"
echo "build listo" | tg-notify -s success -T builds
```

Opciones: `-s status`, `-t título`, `-p proyecto` (por default, el repo git o el directorio actual), `-T tema`, `-a agente` y `-q` para enviar sin sonido. Requiere `curl` y `jq`.

Si el servicio no responde, **sale con 0** y anota el intento en `~/.local/state/agent-notify/failed.log`. El token se pasa a curl por stdin, así que no aparece en `ps`.

## Integración con agentes

### Claude Code

```bash
source ~/.config/agent-notify/env
claude mcp add --transport http --scope user notify http://bazzite.local:8787/mcp \
  --header "Authorization: Bearer $NOTIFY_API_TOKEN"
claude mcp list
```

**Hook `Notification`:** se dispara cuando Claude espera permiso o input. Agrégalo a `~/.claude/settings.json`:

```json
{
  "hooks": {
    "Notification": [
      { "hooks": [ { "type": "command", "command": "~/.local/bin/agent-notify-claude-hook" } ] }
    ]
  }
}
```

**Hook `Stop`** (opcional, **no recomendado**): se dispara en cada turno y genera ruido. Si de verdad lo quieres, la entrada sería:

```jsonc
// "Stop": [ { "hooks": [ { "type": "command", "command": "~/.local/bin/tg-notify -s info -a claude-code -q 'turno terminado'" } ] } ]
```

**Snippet para el `CLAUDE.md` global** (o `~/.config/agents/`):

```markdown
## Notificaciones (MCP `notify`)
Usa la tool `notify` para avisarme por Telegram SOLO cuando:
- termines una tarea larga que te pedí (status success, o error si falló);
- estés bloqueado y no puedas seguir sin mí (status error);
- necesites una decisión o aprobación (status waiting).
No la uses por cada paso ni en tareas cortas en las que estoy presente. Incluye `agent` y `project`.
```

### opencode

Edita `~/.config/opencode/opencode.json`. En el formato actual (V2) los servidores van bajo `mcp.servers`. Sin `"oauth": false`, opencode intenta OAuth.

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "notify": {
        "type": "remote",
        "url": "http://bazzite.local:8787/mcp",
        "oauth": false,
        "headers": { "Authorization": "Bearer {env:NOTIFY_API_TOKEN}" }
      }
    }
  }
}
```

`NOTIFY_API_TOKEN` tiene que existir en el entorno donde arranca opencode. Si no existe, `{env:…}` se sustituye por una cadena vacía y el servicio responde 401.

### Kiro

Edita `~/.kiro/settings/mcp.json`. **Kiro exige HTTPS para URLs remotas, salvo `localhost`**, así que fuera del box necesitas un túnel SSH:

```bash
ssh -N -L 8787:localhost:8787 agents-box   # déjalo corriendo (autossh o launchd)
```

```json
{
  "mcpServers": {
    "notify": {
      "url": "http://localhost:8787/mcp",
      "headers": { "Authorization": "Bearer ${NOTIFY_API_TOKEN}" },
      "autoApprove": ["notify"]
    }
  }
}
```

Kiro solo expande las variables de entorno aprobadas (ajuste *Mcp Approved Env Vars*). Si no aprobaste `NOTIFY_API_TOKEN`, pon el token literal en el archivo y protégelo con `chmod 600`.

## Tests

No hay Go instalado ni en la Mac ni en el box: todo corre en Docker.

```bash
DOCKER_HOST=ssh://agents-box docker build --target test .
```

El build ejecuta `go vet` y `go test -race`. Los tests usan un mock de la Bot API (`internal/telegram/telegramtest`) a través de `TELEGRAM_API_BASE` y nunca tocan la API real. Cubren:

- escape de HTML, mapeo de emoji y truncado (ASCII, entidades y emoji de 2 unidades UTF-16);
- 401 en `/notify` y `/mcp`, envío correcto y errores 400 y 502 sin filtrar el token;
- 429 con `retry_after`, 5xx con backoff exponencial y el corte a los 3 intentos;
- `migrate_to_chat_id` sin reintento, y redacción del token en errores de red;
- creación y persistencia de temas (también tras reabrir el store), creación concurrente única y recuperación de `thread not found` con un solo reintento;
- la tool MCP listada e invocable desde un cliente MCP real.

## Fuera de alcance

Interacción bidireccional: responder o aprobar desde Telegram, o usar botones inline. El diseño no la impide, porque `notify.Service.Notify` está aislado y regresa el `message_id`.
