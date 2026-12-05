# Integración con Nod (n8n Labs)

[Nod](https://github.com/n8n-io/nod) es el agente personal open source de n8n Labs: hace mandados en
sitios y apps reales desde "su propia computadora", y pregunta antes de actuar. Este documento analiza
qué es, cómo se compara con ATC y por dónde se integraría. Es un análisis de fuentes (dic 2026); Nod
está en *research preview*, así que los detalles de su API pueden cambiar.

## Qué es Nod

Un asistente personal que recibe la tarea completa ("persigue esa factura hasta que la paguen",
"cancela esa prueba gratuita") y la ejecuta por su cuenta: navega sitios reales, usa Gmail, Calendar,
Slack, Notion, y pregunta antes de todo lo que no cubre lo que pediste. Se le habla desde su app de
escritorio, por Telegram o por WhatsApp.

Fuentes principales: [README del repo](https://github.com/n8n-io/nod),
[arquitectura](https://nod.n8n.io/docs/how-it-works/architecture/),
[aprobaciones](https://nod.n8n.io/docs/trust/approvals/),
[canales](https://nod.n8n.io/docs/use/channels/) y
[conexiones MCP/API/CLI](https://nod.n8n.io/docs/connect/mcp-api-cli/).

## Cómo funciona

- **Un proceso Node y unos cuantos contenedores Docker**, en la máquina que corre Nod (escritorio o
  servidor autoalojado): API Fastify + runtime del agente (sobre el runtime [Pi](https://github.com/earendil-works/pi)),
  PostgreSQL con pg-boss, y contenedores de workspace Linux y de navegador Chromium aislados.
- **El sandbox es una computadora propia:** los comandos corren en un contenedor bloqueado; las llaves
  de los proveedores de modelo y las credenciales nunca entran al workspace ni al navegador. Las
  contraseñas y tarjetas las inyecta *Vault* directamente en el sitio, sin pasar por el modelo.
- **Aprobación ("trust check") en el servidor, no en el prompt:** cada acción en una app conectada y
  cada paso del navegador que pueda enviar o cambiar algo pasa por un checker que compara la acción
  contra tus palabras y tus reglas. Lo que no cubren tus palabras espera tu "sí" (botones en su canal,
  o tarjeta en la app). Las lecturas y borradores corren solas por defecto. El contenido externo
  (páginas, correos, resultados de tools) llega al modelo marcado como dato, no como instrucciones.
- **Memoria persistente y visible:** notas que puedes ver, editar y olvidar, aprendidas solo de tus
  mensajes (nunca de las páginas que lee). Benchmarks: 93.2 % de recall en LongMemEval-S y 0 de 216
  memorias falsas en WhisperBench.
- **Scheduling y trabajo de fondo:** tareas programadas ("vigila esta página y avísame si cambia") y
  *standing instructions* ("cuando Ana mande una factura, reenvíala a…"), con el mismo trust check.
- **Modelo a elección:** OpenAI, Anthropic, Gemini, OpenRouter, Bedrock, Vertex, Azure, 20+ más, o
  modelo local; o sesión con ChatGPT Plus/Pro.
- **Conexiones salientes:** además de apps por Composio, se conecta a **servidores MCP (Streamable
  HTTP), APIs HTTP y CLIs** propios — hoy, con la especificación *Agent Plugins 1.0.0* y el flujo
  manual "Connect MCP". Las direcciones privadas (localhost, red propia, Tailscale) se permiten solo
  si el usuario las escribe él mismo; el token se guarda cifrado en Vault y el servidor lo inyecta en
  cada llamada. Cada acción por esas vías pasa por el mismo trust check.

## Estado del proyecto

- **Research preview:** no es una API estable; esperar cambios antes de construir integraciones frágiles.
- **Apache 2.0**, con OpenSSF Best Practices; escrito en TypeScript sobre Node.js 24, Fastify, React,
  Electron y PostgreSQL. Escritorio: macOS 14+, Windows 11 (preview) y Linux x64 (preview); también
  autoalojado con compose.
- **Benchmarks propios:** 98 % de tareas terminadas en 226 mandados × 3 corridas (678), con **0 acciones
  no autorizadas**; resultados con GPT-6.1 Sol (oct 2026) en apps y sitios simulados. Prometen el método
  y los evals para correrlos uno mismo.
- **Roadmap:** managed hosting, llamadas telefónicas, Nod para equipos, y extender la personalización
  (skills y tools sin tocar el core — parte ya existe vía Agent Plugins).

## Comparación con ATC

Los dos son agentes con **aprobación humana explícita** y postura local-first, pero resuelven problemas
distintos:

| | ATC | Nod |
|---|---|---|
| Problema | Infraestructura de notificación y decisión para **todos tus agentes de código** | Un **asistente personal** que ejecuta mandados en la web y tus apps |
| Quién actúa | El agente (Claude Code, opencode, Kiro, scripts); ATC solo transporta y enruta | Nod actúa por sí mismo (workspace, navegador, apps) |
| Aprobación | Pregunta con botones por Telegram, con expiración y lista de autorizados; la respuesta vuelve al agente | Trust check por acción, con cita de qué palabras te lo autorizan; tarjetas/botones en su canal |
| Canal | Un bot, un grupo con temas | Su propio bot, **solo chat privado** (ignora grupos y topics) |
| Alcance | Organización: equipos, proyectos, llaves por agente, backoffice, auditoría | Una persona: una conversación, memoria propia, mandados |
| Entrada para agentes | HTTP, MCP, CLIs, inbox | Chat (app/Telegram/WhatsApp), schedules y eventos de sus apps conectadas |

**Dónde se complementan:** Nod extiende la torre a mandados personales fuera del código (trámites en
sitios reales, correos, calendario); ATC le da a Nod —y a todos los demás agentes— un canal común de
avisos, decisiones y órdenes (inbox), visible para todo el equipo, no solo para la cuenta vinculada de
Nod. **Dónde se solapan:** ambos preguntan al humano antes de actuar; si Nod usa las dos vías a la vez,
hay doble capa de aprobación (la de Nod y la de ATC). La resolución práctica está en la recomendación
de abajo.

## La restricción de Telegram: un consumidor por bot

La Bot API entrega updates por `getUpdates` (long polling) **o** webhook, nunca ambos, y **un solo
consumidor por bot**: dos procesos en polling sobre el mismo token se roban los updates y reciben
errores 409 (`Conflict: terminated by other getUpdates request`); un webhook activo hace fallar
`getUpdates` con el mismo conflicto.

Nod hace exactamente eso: "keeps one request open to Telegram" (long polling con su bot) o webhook en
modo server. Además, aunque hubiera un bot libre, Nod **solo conversa en el chat privado con la cuenta
vinculada** — ignora mensajes de grupos y topics aunque el bot sea admin, que es justo donde vive ATC.

Consecuencias:

- **Nod y ATC no pueden compartir bot.** Nod necesita su propio bot de BotFather (su propio flujo de
  setup lo exige), o no conectar su canal de Telegram para nada.
- **El "Telegram Trigger" de n8n con el mismo bot del grupo de ATC queda descartado** por el mismo 409
  (y porque un trigger de n8n tampoco puede consumir un bot que ya está en polling). Si algún día se
  quiere un trigger de n8n, tendría bot propio.
- La propuesta de "una sola torre" se sostiene por la vía de abajo: Nod reporta y pregunta por la API
  de ATC, no por Telegram directo.

## Vías de integración

### a) Nod → ATC hoy: Nod usa la API/MCP de ATC como access path — **recomendada**

Nod ya puede conectarse a un servidor MCP privado: **Apps → Connect MCP**, con la URL de ATC
(`http://<host>:8787/mcp`) escrita por el usuario y el bearer de ATC guardado en Vault. Las tools de
ATC (`notify`, `ask`, `inbox`, …) aparecen para Nod como cualquier app conectada, y cada llamada pasa
por su trust check.

- **Esfuerzo: bajo** (configuración, cero código; opcionalmente una regla en Nod del tipo "puedes
  avisar por ATC sin preguntarme" para que cada `notify` no pida aprobación).
- **Beneficio:** los mandados y hallazgos de Nod se reportan en la misma torre que los demás agentes;
  si Nod necesita una decisión del equipo (no de su dueño), usa `ask` con botones en el grupo de ATC;
  puede leer el `inbox` (órdenes del usuario) y confirmarlas con `ack_message`.
- **Riesgo a gestionar:** doble aprobación si Nod también pregunta por su propio canal. Regla práctica:
  lo que Nod decide solo → approval de Nod; lo que escala al equipo o reporta → ATC (notify sin
  aprobación, vía regla). ATC sirve de bitácora común; Nod mantiene su control fino para sus acciones.
- Alternativa sin MCP: las mismas tools por HTTP (`/notify`, `/questions`, `/inbox`) o las CLIs
  `tg-notify`/`tg-ask` como access path de CLI — pero la CLI de ATC se instala por script, no por
  npm/PyPI/HTTPS firmado, así que el camino MCP es el natural hoy.

### b) ATC como app en el catálogo de Nod (Agent Plugins)

Un *app folder* de ATC (carpeta con metadata + PR al repo de Nod, MCP Streamable HTTP) daría una
experiencia de conexión pulida en el catálogo de apps de Nod. Límite conocido: los apps de comunidad
no pueden fijar direcciones privadas (solo el setup de n8n lo permite), así que el usuario seguiría
escribiendo su URL local — es decir, el folder aporta poco frente a "Connect MCP" mientras ATC sea un
servicio local.

- **Esfuerzo: medio** (folder + fixtures + PR + mantenerlo al día contra un proyecto en research preview).
- **Beneficio: bajo hoy**, mayor si Nod estabiliza la spec y permite direcciones privadas o ATC se
  despliega con URL pública.

### c) ATC → Nod: que eventos de ATC disparen flujos en Nod

Hoy **no hay entrada programática documentada en Nod**: los turns nacen de mensajes (app, Telegram,
WhatsApp), de schedules o de eventos que su observer detecta en las apps conectadas. No hay webhook ni
API para inyectar un mensaje. Dos caminos:

- **Hoy, emulado:** un *schedule* de Nod que cada X minutos lea la API de ATC (por ejemplo
  `GET /inbox?unacked=1` vía un access path HTTP) y "avise si algo cambia" — el patrón exacto de sus
  scheduled checks. Es pull, no push: la latencia es la granularidad del schedule, pero funciona con
  lo que existe.
- **Después:** el webhook push de ATC (fase 2 del plan del canal abierto,
  [docs/plans/inbox-delegacion.md](../plans/inbox-delegacion.md)) es el otro extremo del cable — pero
  para que sirva hacia Nod, Nod tiene que publicar un endpoint receptor, que hoy no existe. Revisar
  cuando aterrice su roadmap (API inbound o la pieza de "add your own skills and tools").

- **Esfuerzo:** bajo (emulado) / bloqueado (push real).
- **Beneficio:** medio — evita revisar el inbox a mano; el pull con schedule cubre el 80 %.

### d) Descartada: "Telegram Trigger" de n8n con el bot de ATC

Por el 409 explicado arriba (un solo consumidor por bot), y porque además Nod ignora grupos. No
hacerla.

## Recomendación, por fases

1. **Ahora (vía a):** conectar Nod a ATC por "Connect MCP" (URL privada escrita a mano + bearer en
   Vault); regla en Nod para que `notify` corra sin aprobación; `ask` de ATC solo para decisiones del
   equipo. Bot de Nod **separado** si se conecta su canal de Telegram — nunca el de ATC. Nada que
   instalar en ATC.
2. **Después (vía c emulada):** schedule de Nod que sondee `GET /inbox` de ATC para que las órdenes del
   usuario lleguen a Nod sin revisar a mano.
3. **Más adelante (vía b y c real):** app folder en el catálogo de Nod y push real, cuando Nod tenga
   API inbound estable y ATC tenga el webhook push de la fase 2 del plan del inbox.
4. **Nunca (vía d):** compartir bot entre Nod, ATC o un trigger de n8n.

## Qué necesitaría ATC

Nada en código para la fase 1: la superficie actual (MCP + HTTP + bearer) alcanza. Para las fases
posteriores ayuda lo ya planificado: el **webhook push** del plan del canal abierto (fase 2 en
[docs/plans/inbox-delegacion.md](../plans/inbox-delegacion.md) y [roadmap](../roadmap.md)), y ninguna
pieza específica de Nod mientras su lado no exponga un receptor.

## Seguridad

- El bearer de ATC en Nod vive en Vault, fuera del chat y del modelo; Nod lo inyecta por llamada.
  Aun así, considera una llave de agente dedicada para Nod cuando la fase de llaves del
  [roadmap](../roadmap.md) aterrice, para poder revocarla sin rotar las demás.
- La dirección de ATC solo la debe escribir el usuario en el setup de Nod (regla de Nod: nunca una
  dirección que proponga el modelo).
- Cada llamada de Nod a las tools de ATC queda en la auditoría de ambos lados (Usage de Nod y
  bitácora de ATC).
- Sin tokens ni hostnames reales en la config de ejemplo, como en todo el repo.

## Fuentes

- Repo y README: <https://github.com/n8n-io/nod> (Apache 2.0, research preview)
- Sitio y docs: <https://nod.n8n.io/> — arquitectura, aprobaciones y trust, canales (Telegram/WhatsApp),
  benchmarks, conexión de MCP/APIs/CLIs, apps personalizadas (Agent Plugins 1.0.0)
- Plan del canal abierto y webhook push: [docs/plans/inbox-delegacion.md](../plans/inbox-delegacion.md)
- Roadmap de ATC: [docs/roadmap.md](../roadmap.md)
