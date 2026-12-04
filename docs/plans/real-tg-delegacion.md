# Plan: real-tg + housekeeping, delegado en paralelo

**Fecha:** 2026-12-04 · **Orquestador:** opencode (Bazzite) · **Ejecución de pruebas:** lab02

## Objetivo

Implementar el perfil **real-tg** del stage de ATC (bot de pruebas + bot
gobernador + limpieza determinística por ledger) y dejar el housekeeping
pendiente resuelto, delegando el trabajo en tareas paralelas aisladas por
archivos, con integración secuencial al final.

## Principio de aislamiento

Cada tarea tiene un **scope de archivos exclusivo** y se ejecuta en un
worktree git propio (evita conflictos de escritura). El contrato de
interfaz entre tareas está congelado ANTES de lanzar la paralela.

## Contratos congelados (los dos tasks paralelos trabajan contra esto)

### Variables de entorno

```bash
# stage/.env (mock, default) — lo que ya existe sigue igual
ATC_STAGE_TG_BASE=http://telegrammock:8089   # nuevo: base de la Bot API

# stage/real/.env-real (chmod 600, gitignore) — modo real
TELEGRAM_BOT_TOKEN=        # token del bot SUT (nivel deploy: solo manage topics)
GOV_BOT_TOKEN=             # token del bot gobernador (topics+delete+pin)
TELEGRAM_CHAT_ID=          # del grupo de pruebas (-100…)
TELEGRAM_ALLOWED_USER_IDS= # tú
ATC_API_TOKEN=             # generado (openssl rand -hex 32)
ATC_STAGE_TG_BASE=https://api.telegram.org
```

### Archivos (scope por tarea)

```
T1: stage/compose.yaml, stage/up.sh, stage/reset.sh, stage/env.example,
    .gitignore (stage/real/.env-real, stage/real/ledger.json),
    cmd/telegrammock/* (métodos de gobernador + tests)
T2: stage/real/lib.sh, stage/real/prepare.sh, stage/real/cleanup.sh,
    stage/real/smoke-real.sh, stage/real/env.real.example
T4 (orquestador): docs/stage.md, README, commits finales, push
```

### Ledger (stage/real/ledger.json, gitignored, en el host — sobrevive a reset)

```json
{"version":1,
 "topics":[{"name":"stage-2026-12-04T2030","id":42}],
 "messages":[{"chat_id":"-100…","message_id":101}],
 "unpinned_at":"2026-12-04T20:30:00Z"}
```

Reglas: append-only; cleanup relee en orden inverso; el ledger NUNCA se
borra con reset — solo se vacía tras un cleanup exitoso (los huérfanos
del API son imposibles de descubrir después).

### Métodos del mock que T1 agrega (para que T2 sea testeable sin tokens)

`deleteForumTopic`, `closeForumTopic`, `reopenForumTopic`,
`unpinAllMessages`, `pinChatMessage` — mismos shapes que la API real,
con sus tests (camino feliz y error).

## Tareas

### T1 — Infra del stage (compose + ciclo + mock extendido) · subagente A

1. `stage/compose.yaml`: `TELEGRAM_API_BASE: ${ATC_STAGE_TG_BASE:-http://telegrammock:8089}`;
   servicio `telegrammock` bajo profile `mock`; `atc` siempre arriba
   (revisar `depends_on` — si el perfil no está activo no debe romper).
2. `stage/up.sh` acepta `--real` (exige `stage/real/.env-real` completo,
   valida con `getMe` de AMBOS bots); default sigue siendo mock.
3. `stage/reset.sh` acepta `--real` (ejecuta cleanup.sh de T2 si existe;
   si no, avisa y baja igual).
4. `cmd/telegrammock`: métodos del gobernador + tests (`gofmt`/`vet`/
   `go test -race` limpios).
5. Verificación: en lab02, `up.sh && smoke.sh` → 13/13 (modo mock sin cambios).

### T2 — Scripts del gobernador (ledger, prepare, cleanup, smoke real) · subagente B

1. `lib.sh`: helpers Bot API (`tg_call <bot_token> <method> <json>` con
   manejo de errores, ledger read/append/update con lock).
2. `prepare.sh`: replay de ledger previo → grupo en estado base
   (unpinAllMessages + borra temas del ledger) → crea tema
   `stage-<ts>` → registra. Idempotente (correrlo 2× deja el mismo estado).
3. `cleanup.sh`: replay inverso del ledger → grupo limpio → ledger vacío.
4. `smoke-real.sh`: checks interactivo (notify/ask/texto/temas/`thread
   not found` al borrar tema con SUT?) — el borrado lo hace el
   gobernador; SUT manda y verifica recuperación. Espera tus clics con
   timeouts; dogfooding: confirma entrega preguntando por Telegram.
5. `env.real.example` versionado con placeholders (sin valores reales).
6. Verificación hermética: prepare.sh + cleanup.sh corriendo contra el
   mock extendido de T1 (subiendo el stage en modo mock), 2× idempotencia;
   `bash -n` + `shellcheck` limpios.

### T3 — Housekeeping con decisión tuya (no lanza sin tu OK)

- `agentjob` versionado: repo nuevo `SyNeto/lab` (necesita tu permiso para
  crear repo) o directorio dentro de un repo existente.
- Rotación del `ATC_API_TOKEN` de producción (sí/no).
- Quitar `notify-stage` del opencode global (sí/no).

### T4 — Integración (orquestador, secuencial, después de T1 ∥ T2)

1. Merge de worktrees en orden: T1 → T2 → resolución de conflictos.
2. `docker build --target test` completo en lab02.
3. `stage/up.sh && stage/smoke.sh` → 13/13 en mock (regresión cero).
4. `stage/real/prepare.sh && stage/real/cleanup.sh` contra mock → idempotencia.
5. Commit por tarea (preserva autoría/attribution), push, `git pull` en lab02.
6. Actualizar `docs/stage.md` (sección real-tg + flujo interactivo).

## Paralelismo y riesgos

| Riesgo | Mitigación |
|---|---|
| Conflicto de archivos | Scopes exclusivos + worktrees |
| Deriva del contrato | Congelado arriba antes de lanzar; cambios solo vía orquestador |
| Dos subagentes tocando lab02 a la vez | Solo T1 ejecuta stage/smoke; T2 usa tests de Go + shellcheck; integración completa en T4 |
| Tokens reales aún no existen | Todo T1/T2 es testeable con mock; lo real queda listo para cuando los tengas |
| smoke-real no es CI-ejecutable | Es validación manual pre-release; el smoke mock sigue siendo el default |

## Checklist tuyo (en paralelo, cuando quieras — ~5 min)

1. @BotFather `/newbot` ×2: `atc_stage_bot` (SUT) y `atc_stage_gov_bot`.
2. Grupo "ATC Stage" + activar **Topics** (único paso que no hay por API).
3. SUT admin con **Manage topics**; gobernador con **Manage topics +
   Delete messages + Pin**.
4. Tokens → me avisas (yo los escribo en `stage/real/.env-real` con 600,
   o los pegas tú directo).

## Estado final esperado

- Modo mock: sin cambios (regresión 13/13) y sigue siendo default.
- Modo real: `up.sh --real && prepare.sh && smoke-real.sh && cleanup.sh`
  — preparación y limpieza 100% determinísticas por ledger, sin
  intervención de agentes.
