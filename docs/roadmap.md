# Roadmap: de agent-notify a Asentir

`agent-notify` nació para una persona: un bot, un grupo, un bearer compartido. El objetivo es que una
organización pueda adoptarlo para sus equipos, **autoalojado** (local o en su infraestructura), con un
backoffice para configuración y accesos. El nombre nuevo, **Asentir**, viene del caso central: un agente
pide una decisión y una persona asiente.

Licencia: sigue siendo MIT.

## Modelo

Jerarquía **dentro de una instancia** (una instancia = una organización, o tu lab):

```
Instancia
└── Equipo            slug, nombre, chat de Telegram (o tema)
    ├── Miembros      persona + rol: admin | aprobador | observador (id de Telegram vinculado)
    ├── Proyectos     enrutamiento: proyecto → equipo (+ tema)
    └── Agentes       llave propia, ligada al equipo, con permisos (notify, ask)
```

- Un agente solo pregunta, lee y hace ack dentro de su equipo.
- Solo los aprobadores del equipo responden sus preguntas.
- La instalación actual se convierte en una instancia con un equipo `default`, sin romper a ningún cliente.

**Fuera de alcance por ahora:** federación entre instancias (instancias locales que reportan a una central),
multi-organización en una instancia y otros canales (Slack, Teams). El esquema usa ids de texto globales
para no cerrar esas puertas.

## Fases

### Fase 0: nombre
Renombrar módulo, binario, imagen, docs y repo a `asentir`, manteniendo compatibilidad (variables
`NOTIFY_*` y CLIs `tg-*` siguen funcionando con aviso de obsoleto).

### Fase 1: cimientos (sin interfaz web)
1. Store: equipos ✅ (rama `pilot/teams-store`), miembros, proyectos y llaves de agentes.
2. Bootstrap: al arrancar, si no hay equipos, crea `default` con `TELEGRAM_CHAT_ID` y
   `TELEGRAM_ALLOWED_USER_IDS` como aprobadores. El `.env` queda solo para arrancar.
3. Llaves por agente: se guardan como hash, se muestran una sola vez, revocables. `NOTIFY_API_TOKEN`
   sigue valiendo como llave de administrador de la instancia.
4. Autorización por equipo en preguntas y avisos (`team_id` en `questions`).
5. Enrutamiento: el equipo de la llave decide chat y aprobadores; el proyecto puede fijar el tema.
6. CLI de administración (`asentir team|member|project|key …`) y API `/v1/admin` sobre los mismos servicios.

### Fase 2: backoffice
Web embebida en el mismo binario (un contenedor): login local y OIDC, equipos, miembros, llaves,
historial de preguntas, bitácora de auditoría y responder preguntas desde la web.

### Fase 3: políticas
Escalamiento si nadie responde, aprobaciones múltiples, horario laboral, límites por agente.

### Fase 4: empaquetado para organizaciones
Postgres como opción junto a SQLite, chart de Helm, métricas, guía de adopción.

## Cómo se trabaja

- Un issue por tarea con archivos, firmas, tests esperados y definición de terminado.
- Etiquetas:
  - `implementador:glm` para tareas acotadas;
  - `revision:estricta` para lo que toca concurrencia, seguridad, autorización o migraciones de datos.
- Todo cambio pasa `gofmt`, `go vet` y `go test -race` y una revisión antes del merge.
