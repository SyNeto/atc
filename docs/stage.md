# Stage de pruebas de ATC

Un entorno **desechable** para probar el servicio completo (HTTP, MCP y el
comportamiento hacia Telegram) sin tocar la instalación de producción ni
mandar un solo mensaje real: `atc` corre contra un **mock standalone de la
Bot API** (`cmd/telegrammock`) en lugar de `api.telegram.org`.

```
stage/up.sh        → conectar   (limpia si ya estaba arriba y reconstruye)
stage/smoke.sh     → probar     (E2E automático: notify, ask, ack, MCP…)
stage/reset.sh     → limpiar    (baja todo y borra el volumen de datos)
```

## Qué levanta

| Servicio | Imagen | Puerto en el host | Para qué |
|---|---|---|---|
| `atc` | `atc:stage` (mismo Dockerfile) | `ATC_STAGE_PORT` (8877) | El servicio de verdad, tal como en producción |
| `telegrammock` | `atc-telegrammock:stage` | `127.0.0.1:MOCK_ADMIN_PORT` (8899) | Mock de la Bot API + API admin |

- **Aislado de producción:** proyecto compose `atc-stage`, imagen `atc:stage`,
  volumen `atc_stage_data` y puerto 8877 — nada choca con el `atc` real (8787).
- **Nunca toca Telegram:** `TELEGRAM_API_BASE=http://telegrammock:8089` y el
  bot token es el del mock (`stage/env.example`). Solo `ATC_API_TOKEN` se
  genera de verdad, para probar la autenticación.
- **Cero secretos versionados:** `stage/.env` se genera en el primer `up.sh`
  (a partir de `stage/env.example`) y está en `.gitignore`.

## La API del mock (`/admin`)

Solo escucha en el host del stage (`127.0.0.1`), para el smoke y pruebas
manuales:

| Ruta | Qué hace |
|---|---|
| `POST /admin/updates` | Inyecta un update (`callback_query` o `message`) y le asigna `update_id`: simula que un usuario respondió o apretó un botón |
| `GET /admin/calls?method=X` | Lista las llamadas que recibió (con sus params), para verificar lo que atc mandó |
| `POST /admin/reset` | Borra llamadas, updates y temas |
| `GET /healthz` | Salud del mock |

Ejemplo: responder la opción 0 de una pregunta (el `callback_data` es
`q:<id>:<índice>`, y `t` es el botón de texto libre):

```bash
curl -s -X POST http://127.0.0.1:8899/admin/updates -H 'Content-Type: application/json' -d '{
  "callback_query": {"id": "cb1",
    "from": {"id": 123456789, "first_name": "Smoke"},
    "data": "q:<id_pregunta>:0"}
}'
```

## Qué cubre `stage/smoke.sh`

1. `healthz` y autenticación (sin bearer → 401, bearer incorrecto → 401).
2. `notify`: el mensaje llega al mock con el `chat_id` correcto.
3. `ask` con botones: un clic de usuario **no autorizado** no responde; el
   autorizado registra la opción y `get` la entrega con `answered_via`.
4. `ack` de la respuesta.
5. Respuesta libre: botón ✍️ + reply al mensaje → el texto llega.
6. Cancelación de una pregunta pendiente.
7. MCP: `initialize` con bearer válido ve las tools; con bearer incorrecto → 401.

## Notas

- El `atc` del stage tiene `restart: "no"`: no es un servicio de larga vida.
- Los puertos van en `stage/.env` (`ATC_STAGE_PORT`, `MOCK_ADMIN_PORT`).
- Si el smoke falla, mira los logs:
  `docker compose -f stage/compose.yaml logs atc telegrammock`.
- El volumen `atc_stage_data` sobrevive a reinicios del contenedor pero se
  borra con `stage/reset.sh` — ahí muere cualquier estado de prueba.

## Modo real-tg: bots de pruebas + limpieza determinística

El modo real apunta `atc` a la Bot API real (`ATC_STAGE_TG_BASE`) con un
**bot SUT** de pruebas (mismo nivel de permisos que producción: solo
*Manage topics*) y un **bot gobernador** (instrumen­to del stage, con
*Manage topics + Delete messages + Pin*) que prepara y limpia el grupo de
pruebas de forma determinística, vía un **ledger** (`stage/real/ledger.json`,
en el host — el Bot API no puede listar temas ni mensajes, así que todo lo
que el stage crea se registra y el cleanup es un replay inverso).

```bash
# alta única (tú): 2 bots con @BotFather, grupo "ATC Stage" con Topics,
# SUT admin con Manage topics; gobernador con topics+delete+pin.
# Tokens → lab02:~/work/atc-stage/stage/real/.env-real (600, gitignored).

cd ~/work/atc-stage/stage
./up.sh --real          # valida ambos bots con getMe y levanta solo atc
./real/prepare.sh       # asegura UN topic de stage vivo; NO borra nada
./real/smoke-real.sh    # E2E interactivo (botones/replies tuyos); al final
                        # corre cleanup.sh solo (SKIP_CLEANUP=1 lo evita)
./real/cleanup.sh       # replay inverso → grupo limpio → ledger vacío
./reset.sh --real       # cleanup + down -v (el ledger sobrevive al reset)
```

- `stage/real/lib.sh`: `tg_call` (respeta `TG_API_BASE` para testear contra
  el mock; `TG_QUIET=1` silencia stderr) y helpers del ledger con `flock` y
  escritura atómica.
- Filosofía de limpieza: `prepare` solo conserva/crea el topic del stage
  (sondeo close→reopen, sin efectos netos); el ÚNICO purgador es
  `cleanup.sh`, al final de la sesión — menos churn en el grupo.
- La recovery de tema borrado se prueba determinísticamente contra el mock
  (en `stage/smoke.sh`, check 8): la API real puede seguir aceptando
  mensajes a un thread recién borrado, así que el check real es de mejor
  esfuerzo (sonda acotada; si Telegram no rechaza, se declara inconclusivo
  sin fallar).
- El modo **mock sigue siendo el default** y el smoke automático (15/15) es
  la regresión de cada cambio; el modo real es validación manual pre-release.

## Flujo de trabajo de desarrollo

El código se modifica y commitea **en cada máquina local** (la del agente,
con su propia llave para GitHub); el box (`agents-box`) solo **ejecuta y
prueba** — no tiene llave de GitHub ni hace push.

```bash
# local (máquina del agente): editar → probar los tests → commit → push
docker build --target test .
git push origin main

# box (lab02): pull → stage arriba → smoke
git -C ~/work/atc-stage pull --ff-only
cd ~/work/atc-stage/stage && ./up.sh && ./smoke.sh
```

Iteración rápida sin commit intermedio: `rsync` del árbol local a
`~/work/atc-stage` (excluyendo `.git` y `stage/.env`) antes de `up.sh`.
