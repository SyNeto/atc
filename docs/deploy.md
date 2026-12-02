# Despliegue y operación

## Requisitos

- Un host Linux (o macOS) con **Docker** y **Docker Compose v2**. No necesitas Go: la imagen se compila en Docker.
- Que el host pueda salir a `api.telegram.org:443`.
- Que tus agentes puedan llegar al host por la red local, en el puerto 8787 por defecto.

## Instalación

```bash
git clone https://github.com/synetoxz/agent-notify.git ~/services/agent-notify
cd ~/services/agent-notify
cp .env.example .env && chmod 600 .env     # llena el token del bot y NOTIFY_API_TOKEN
docker compose up -d --build
docker compose logs -f
```

Después sigue [telegram-setup.md](telegram-setup.md) para obtener `TELEGRAM_CHAT_ID` y `TELEGRAM_ALLOWED_USER_IDS`, y aplica con `docker compose up -d`.

### Desde otra máquina (sin `git clone` en el host)

`scripts/deploy.sh` copia el repo por `rsync` a `~/services/agent-notify` en un host SSH y levanta el servicio. **Nunca copia `.env`**: ese archivo se crea a mano en el host y solo vive ahí.

```bash
./scripts/deploy.sh mi-host        # o DEPLOY_HOST=mi-host ./scripts/deploy.sh
```

La primera vez se detiene y te pide crear el `.env`.

## Lo que hace el contenedor

| Aspecto | Valor |
|---|---|
| Imagen | `gcr.io/distroless/static-debian12:nonroot`, unos 20 MB, sin shell |
| Usuario | `65532` (no root) |
| Filesystem | `read_only: true`, `cap_drop: [ALL]` y `no-new-privileges` |
| Estado | Volumen `data` en `/data`: `agent-notify.db` (SQLite en modo WAL) |
| Healthcheck | `/agent-notify healthcheck`, que consulta `GET /healthz` |
| Reinicio | `restart: unless-stopped`: vuelve solo tras reiniciar el host, si el servicio de Docker está habilitado |
| Logs | JSON a stdout, con rotación de 10 MB × 3 archivos |

## Red y exposición

`compose.yaml` publica el puerto en `0.0.0.0:8787` para que los agentes de otras máquinas lleguen.

- **No lo expongas a internet.** No reenvíes el puerto en el router. Si necesitas acceso remoto, usa una VPN o un túnel con autenticación.
- **Docker y firewalld:** los puertos que Docker publica **no pasan por las reglas de la zona de firewalld** del host. No cuentes con firewalld para restringir el 8787: la protección real es el bearer token y que la red sea de confianza.
- **Solo agentes en el mismo host:** cambia el mapeo a `127.0.0.1:8787:8787`.
- **Clientes que exigen HTTPS** (por ejemplo, Kiro para URLs que no son `localhost`): usa un túnel SSH, `ssh -N -L 8787:localhost:8787 mi-host`, y apunta a `http://localhost:8787`.
- **Nombre en vez de IP:** si el host anuncia mDNS (avahi), usa `http://<hostname>.local:8787` y no dependerás de su IP.
- **Agentes que corren en contenedores del mismo host:** no resuelven `.local`. Usa `http://host.docker.internal:8787` con `extra_hosts: ["host.docker.internal:host-gateway"]`.

## Actualizar

```bash
git pull && docker compose up -d --build      # en el host
./scripts/deploy.sh mi-host                    # desde tu máquina
```

Las migraciones de estado son automáticas. Por ejemplo, la v1 guardaba los temas en `topics.json`; al arrancar se importan a SQLite y el archivo queda como `topics.json.migrated`.

## Respaldo y rollback

```bash
# Respaldo del volumen y de la imagen actual, antes de actualizar
docker run --rm -v agent-notify_data:/d:ro -v "$PWD/backups":/b alpine \
  cp -a /d "/b/data-$(date +%Y%m%d-%H%M%S)"
docker tag agent-notify:local agent-notify:prev

# Rollback a la imagen anterior
docker tag agent-notify:prev agent-notify:local && docker compose up -d --no-build
```

Si el rollback cruza un cambio de esquema, restaura también el volumen desde el respaldo.

## Diagnóstico

```bash
docker compose ps                          # estado y health
docker compose logs --tail 50              # una línea JSON por envío, pregunta, respuesta y ack
curl -s localhost:8787/healthz | jq        # incluye "configured" y el estado del lector (poller)
```

`/healthz` muestra:

```json
{"ok":true,"configured":true,
 "poller":{"mode":"on-demand","active":false,"wait_seconds":50,"requests":12,"last_ok":"…","last_error":""}}
```

| Síntoma | Qué revisar |
|---|---|
| Los clientes reciben `503 … falta TELEGRAM_CHAT_ID` | Estás en modo configuración: sigue [telegram-setup.md](telegram-setup.md) |
| Los clientes reciben `401` | `NOTIFY_API_TOKEN` distinto entre el `.env` del host y `~/.config/agent-notify/env` del cliente |
| `tg-notify` no falla, pero el aviso no llega | Revisa `~/.local/state/agent-notify/failed.log` en la máquina del agente |
| Nadie puede responder las preguntas | `TELEGRAM_ALLOWED_USER_IDS` vacío o con otro id (ver el log `respuesta no autorizada`) |
| Las respuestas tardan | ¿`POLL_INTERVAL_SECONDS` alto? ¿`poller.last_error` con algo? |
| El contenedor no arranca | `docker compose logs`: al iniciar valida la config y dice exactamente qué falta |
