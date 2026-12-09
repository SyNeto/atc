# Plan: "Canal abierto" — inbox usuario→agente

**Fecha:** 2026-12-04 · **Orquestador:** opencode (Bazzite) · **Pruebas:** lab02

## Problema

Hoy el humano de ATC solo puede RESPONDER preguntas pendientes: no puede
originar trabajo desde el celular. Falta el primitivo usuario→agente.

## Decisión de diseño (congelada)

- **Captura:** modo privacidad del bot sin cambiar. Entra al inbox solo:
  (a) reply a un mensaje del propio bot que NO responda una pregunta
  pendiente, o (b) mensaje que empieza con `/t` (o `/t@<bot>`, opcional
  espacio). Todo lo demás se ignora (ruido de grupo).
- **Entrega v1:** pull. MCP `inbox` (con `wait_seconds`, como `get_answer`)
  y `ack_message`; HTTP `GET /inbox` + `POST /inbox/{id}/ack`. Sin
  webhooks ni push en esta fase (fase 2: push a opencode server).
- **Sin variables de entorno nuevas** (no hay INBOX_MODE en v1).

## Contratos congelados

### Esquema SQLite (aditivo, T-A)

```sql
CREATE TABLE IF NOT EXISTS inbox (
  id TEXT PRIMARY KEY,
  team_id TEXT NOT NULL DEFAULT '',
  chat_id TEXT NOT NULL,
  thread_id INTEGER NOT NULL DEFAULT 0,
  user_id INTEGER NOT NULL,
  user_name TEXT NOT NULL,
  text TEXT NOT NULL,
  reply_to_message_id INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  acked_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS inbox_unacked ON inbox(acked_at, created_at);
```

### Reglas de ruteo (T-A, en `main.go`)

1. `text` empieza con `/t` o `/t@<bot_username>` → inbox SIEMPRE (aunque
   sea reply a una pregunta).
2. reply a mensaje del propio bot (`reply_to_message.from.id == bot_id`):
   primero `asks.TryHandleMessage` (nuevo método de `ask.Service`, misma
   lógica de `handleReply` pero devuelve `answered bool`); si respondió una
   pregunta pendiente → NO va al inbox; si no → inbox.
3. cualquier otro mensaje → flujo actual (ask lo ignora).
4. `bot_id`/`bot_username`: `serve` llama `cli.GetMe()` una vez al arrancar;
   si falla → WARN y solo la regla 1 funciona.

### API Go (T-A)

- Nuevo paquete `internal/inbox`: `Service` con `Add` (via store),
  `ListUnacked(limit)`, `Ack(id)`, `Wait(ctx, timeout)` (canal broadcast al
  agregar; el HTTP/MCP hace el long-poll con `wait_seconds` 0–50).
- Store: `InboxAdd(...) (id, error)`, `InboxListUnacked(limit)`, `InboxAck(id)`,
  struct `InboxMsg`.
- `ask.Service.TryHandleMessage(ctx, m) (answered bool)` — reusa la lógica
  de `handleReply`; `HandleUpdate` no cambia firma.

### View JSON (congelado, T-B)

```json
{"messages":[{"id":"abc","from":{"id":730026987,"name":"SyNeto"},
 "text":"corre los tests","reply_to_message_id":123,"thread_id":0,
 "created_at":"2026-12-04T23:00:00Z","acked":false}]}
```

### Rutas y tools (T-B)

- HTTP: `GET /inbox?wait=N&unacked=1` (askScope, como /questions) y
  `POST /inbox/{id}/ack`.
- MCP: `inbox {wait_seconds?, unread_only?=true}` y `ack_message {id}` —
  descripciones en español, estilo de las tools existentes.

## Tareas (paralelas, scopes de archivos exclusivos)

### T-A — store + inbox service + ruteo · subagente 1
Archivos: `internal/store/**` (tabla + métodos), `internal/inbox/**` (nuevo),
`internal/ask/ask.go` (+`TryHandleMessage`) y `cmd/atc/main.go` (wiring:
GetMe, router, warn si GetMe falla). Tests: store (add/list/ack/orden),
service (wait/broadcast), ask (reply a pregunta → answered, reply a bot sin
pregunta → no answered), ruteo. `gofmt`/`vet`/`go test -race` limpios.

### T-B — HTTP + MCP + smoke de mock · subagente 2
Archivos: `internal/httpapi/**` (rutas + auth + wait), `internal/mcpserver/**`
(tools), `stage/smoke.sh` (check 9: inyecta vía `/admin/updates` un reply a
mensaje del bot (from.id 987654) y un `/t …` → `GET /inbox` los lista →
ack → dejan de listar). Tests httpapi (auth 401, list, ack, wait).

### T-C — skill + docs · subagente 3
Archivos: `skills/telegram-notify/**`, `docs/agents.md`, `docs/api.md`,
`README.md`, `AGENTS.md` (mapa). Instrucciones del agente: revisar inbox al
arrancar una tarea y entre pasos largos, ack después de actuar, reportar lo
actuado con notify; guía del usuario (reply al bot / `/t`); sin valores
reales ni tokens. Referencias a nombres de la API congelada arriba.

## Integración (orquestador)

1. Merge T-A → T-B → T-C (scopes disjuntos; conflicto esperable solo en
   README/AGENTS si T-B tocara algo — no debe).
2. `docker build --target test` completo en lab02 + shellcheck de scripts.
3. Stage en lab02: modo mock, `stage/smoke.sh` **16/16**.
4. Validación real opcional: `up.sh --real` + la tool MCP `inbox` desde esta
   sesión (yo mandando /t desde el grupo) — igual que se validó real-tg.
5. Commit/push por tarea; bitácora; updates Telegram cada ~15 min.

## Riesgos

| Riesgo | Mitigación |
|---|---|
| Doble ruteo (reply a prompt entra a inbox Y responde) | Regla 2: ask primero, inbox solo si no respondió; test específico |
| GetMe no disponible al arrancar | WARN + degradación a regla 1 (/t siempre funciona) |
| Spam de humanos en grupos con gente | Modo privacidad intacto: solo replies al bot y /t |
| Conflicto README/AGENTS entre T-B y T-C | T-B no toca docs (scope); T-C los integra |

## Addendum (v0.2.0): etiquetas y feedback de captura

El uso real multi-agente y multi-tópico mostró dos capturas equivocadas
(woo-docs, 2026-12-09): un reply hecho para etiquetar a alguien quedó
registrado como *respuesta* de un ask — Telegram omite `reply_to_message.from`
en mensajes viejos, así que el reply no calificaba por `Qualifies` y el flujo
de siempre lo comía igual — y los replies de etiquetado sobre notificaciones
del bot entran al inbox como órdenes.

- **Filtro anti-etiquetas:** un reply cuyo texto es SOLO menciones (`@usuario`,
  separadas por espacios/comas/saltos, con adornos de emoji o puntuación) se
  descarta: no responde asks, no entra al inbox y deja audit
  (`inbox.discarded`, sin el texto). Aplica en la regla 2 y en la regla 3
  (vía router). Un reply con cualquier otra palabra ("@fulano revisa esto")
  se procesa normal, y la regla 1 (`/t`) nunca se filtra.
- **Feedback de captura:** el bot reacciona al mensaje del usuario — 👏 cuando
  su reply quedó registrado como respuesta de una pregunta, 👍 cuando entró al
  inbox (emojis del set permitido de Telegram). Mecánica: `Reactor`
  (`setMessageReaction` del client) + hook `ask.OnAnswer`; sin reactor el
  router sigue funcionando igual.
- **Herramientas:** `telegrammock` y `telegramtest` soportan
  `setMessageReaction`; el smoke de stage queda en 28 checks (sección
  "etiquetas y feedback"). Tests unitarios del router cubren el filtro en
  ambas reglas, el caso sin `from` en el reply y las reacciones.
