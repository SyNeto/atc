# PoC: ecosistema Nod + n8n + ATC (2026-12-06/07)

Registro del PoC montado en **lab02** (`agents-box`) para conectar Nod
(autoalojado) a la torre ATC usando n8n como puente. Complementa el análisis de
[`docs/integrations/nod.md`](../integrations/nod.md): aquí queda *qué se instaló,
cómo quedó conectado y qué se aprendió*, como referencia de la prueba. No es
parte del servicio ATC: toda la pieza vive en el box (n8n + Nod), no en este repo.

## Topología

```
Nod (lab02, :4310 loopback)
  └─ Connect MCP → app n8n (owner-supplied, única que acepta LAN; issue #902)
       └─ workflows webhook → ATC (lab02:8787, Bearer)
```

- Connect MCP de Nod **rechaza direcciones privadas/LAN** (issue #902 abierto);
  la única excepción es su built-in de **n8n**, que sí acepta
  `http://192.168.68.103:5678`. Por eso n8n es el puente.
- Los workflows que Nod puede ejecutar requieren el toggle por workflow
  **"Available in MCP"** (`settings.availableInMCP` vía API).

## Lo instalado en lab02

| Servicio | Dónde | Notas |
|---|---|---|
| Nod server (self-host bundle) | `~/services/nod/nod-server-linux-amd64` | commit `3f8fcd7` del run de Actions, checksums OK; puerto 4310 solo loopback; `NOD_AUTH_TOKEN` en `.env` (600); contenedores con límites de memoria (~1 GB) |
| n8n | `~/services/n8n` (compose) | `N8N_SECURE_COOKIE=false` (solo LAN), binding a la IP del box, telemetría apagada, datos en volumen |

Modelo de Nod: Kimi K3.1 (Moonshot AI). Nod muestra costos en su panel Usage.

## Workflows del puente (exportados en `n8n-workflows/`)

| Workflow | id (archivo) | Trigger | Hace |
|---|---|---|---|
| `ATC · Notify` | `QDcfyyheAJNv1rQZ.json` | webhook POST `/webhook/atc-notify` | → ATC `/notify` → responde el resultado |
| `ATC · Ask` | `VQIa875w09RYvJH9.json` | webhook POST `/webhook/atc-ask` | → ATC `/questions` → ciclo GET `?wait=50` hasta resolver → ack → responde |
| `ATC · Inbox` | `yT1qKP770D7jPwY5.json` | webhook GET `/webhook/atc-inbox` | → ATC `/inbox` → responde mensajes |
| `Mercados MXN (cron)` | `o6XYa0Mld1l5ZfS8.json` | schedule `0 8 * * *` America/Mexico_City + webhook manual | CoinGecko (BTC MXN+24h) → gold-api (XAG) → er-api (USD/MXN) → stooq (XAG 24h, onError continue) → Code (umbrales: contexto si \|BTC\| ≥ 3% o \|plata\| ≥ 2%) → ATC Notify (topic "mercados") |
| `diag mínimo` | `VXgF5NsJHdG2zif7.json` | — | workflow mínimo de bisectación (depuración de la API de n8n) |

Todos los del puente usan la credential `ATC (Bearer)` (httpHeaderAuth,
importada por CLI). Los JSON son export de n8n (`n8n export:workflow --all
--separate`): no contienen datos de credentials, solo referencias por id.

Los workflows del puente ya son dependencia real: Nod habla con ATC solo a
través de ellos y viven en la SQLite de n8n (los exports son el backup).

## Checklist del PoC (cerrado 6/6)

1. ✔ n8n owner creado.
2. ✔ Onboarding de Nod.
3. ✔ Bot de Telegram de Nod (@BotFather nuevo — nunca comparte bot con ATC, 409).
4. ✔ Workflows creados por API.
5. ✔ n8n conectado en Nod (verificado en su DB: status connected).
6. ✔ `notify` ejecutado por Nod vía n8n con trust check (Nod pidió activar el
   toggle "Available in MCP" y reportó el envío).

Prueba del pipeline de mercados: message_id 378, thread 375.

## Lecciones de depuración (n8n, repetidas en el PoC)

1. **PUT /workflows falla silencioso** si el body lleva el campo `active`
   ("Unrecognized key") — sin ese campo persiste. Tres updates perdidos antes
   de bisectarlo con el workflow `diag mínimo`.
2. El runtime no recarga definiciones al vuelo: **restart tras cada update**
   (los PUT sobre un workflow activo aplican "shortly").
3. El API de credentials redacta `data: null` en lecturas: no significa que
   esté vacía (verificar en SQLite con `docker cp`). Importar credentials con
   el server corriendo requiere restart; el API POST guardó `data: null`.
4. Nodo HTTP necesita `authentication: genericCredentialType` +
   `genericAuthType: httpHeaderAuth` en *parameters*, no solo el bloque
   credentials.
5. Code node: mode `runOnceForEachItem` NO acepta `return` de array — usar el
   default (all-items).
6. Fan-out paralelo + Code node que referencia otros nodos = carrera
   ("hasn't been executed"): encadenar en serie.

## Estado y pendientes

- Schedule de Nod "Mercados del día (MXN)" (cron `0 8 * * *` CDMX,
  ~$1.37 USD/mes con Kimi K3.1) convive con el pipeline determinístico de n8n
  ($0). El usuario decide cuál queda.
- Conectar el inbox de ATC a Nod: schedule que sondee `/webhook/atc-inbox`
  (pull) para darle órdenes a Nod desde el grupo de la torre.
- Rotar `NOD_AUTH_TOKEN` (apareció en bitácora/chat; LAN-scoped, riesgo bajo).
