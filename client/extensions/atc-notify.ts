/**
 * Extensión de Pi para ATC: avisa por Telegram cuando Pi termina su turno
 * y queda esperando input del usuario. Es el equivalente del hook
 * "Notification" de Claude Code (client/hooks/claude-notification.sh).
 *
 * Instalación:
 *   cp client/extensions/atc-notify.ts ~/.pi/agent/extensions/
 * Requisitos: tg-notify en ~/.local/bin y ~/.config/atc/env configurado.
 *
 * Pi no tiene un hook "Notification". El evento más cercano es
 * agent_settled ("Pi no va a seguir corriendo solo"). Como se dispara al
 * final de CADA turno, la notificación se filtra por duración mínima del
 * agente para no hacer ruido (el problema del hook "Stop" de Claude Code):
 * ATC_NOTIFY_MIN_SECONDS, default 120. Con 0 avisa siempre.
 *
 * Nunca rompe la sesión: todo va envuelto en try/catch y tg-notify siempre
 * sale 0 (los fallos quedan en ~/.local/state/agent-notify/failed.log).
 */

import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

const MIN_SECONDS = (() => {
  const raw = Number(process.env.ATC_NOTIFY_MIN_SECONDS ?? 120);
  return Number.isFinite(raw) && raw >= 0 ? raw : 120;
})();

function basename(p: string): string {
  const parts = p.split("/").filter(Boolean);
  return parts.length > 0 ? parts[parts.length - 1] : p;
}

export default function (pi: ExtensionAPI) {
  let agentStartedAt: number | null = null;

  pi.on("before_agent_start", async () => {
    agentStartedAt = Date.now();
  });

  pi.on("agent_settled", async (_event, ctx) => {
    try {
      const started = agentStartedAt;
      agentStartedAt = null;
      if (started === null) return;

      const seconds = (Date.now() - started) / 1000;
      if (seconds < MIN_SECONDS) return; // turnos cortos: no molestar

      const cwd =
        ctx.cwd ?? (ctx.sessionManager.getCwd ? ctx.sessionManager.getCwd() : undefined);
      if (!cwd) return;

      // Proyecto: raíz git si se puede, si no basename del cwd (como el hook de Claude Code).
      let project = basename(cwd);
      try {
        const git = await pi.exec("git", ["-C", cwd, "rev-parse", "--show-toplevel"], {
          timeout: 5,
        });
        if (git.code === 0 && git.stdout.trim()) project = basename(git.stdout.trim());
      } catch {
        // sin git o sin permisos: queda el basename del cwd
      }

      let sid = "";
      try {
        sid = ctx.sessionManager.getSessionId ? String(ctx.sessionManager.getSessionId()) : "";
      } catch {
        // sesión efímera o no disponible
      }

      const lines = [`Pi terminó su turno (${Math.round(seconds)} s) y espera tu respuesta`];
      lines.push(`📁 ${cwd}`);
      if (sid) lines.push(`🆔 ${sid.slice(0, 8)}`);

      const tg = process.env.HOME ? `${process.env.HOME}/.local/bin/tg-notify` : "tg-notify";
      await pi.exec(
        tg,
        [
          "-s",
          "waiting",
          "-a",
          "pi",
          "-t",
          "Esperando input",
          ...(project ? ["-p", project] : []),
          lines.join("\n"),
        ],
        { timeout: 30 },
      );
    } catch {
      // una notificación jamás debe tumbar la sesión de Pi
    }
  });
}
