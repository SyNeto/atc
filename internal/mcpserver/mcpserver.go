// Package mcpserver expone la tool MCP "notify" por streamable HTTP.
package mcpserver

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agent-notify/internal/notify"
)

const toolDescription = `Envía una notificación por Telegram al usuario (grupo "SyNeto Lab").

Úsala SOLO en estos casos:
- Terminaste una tarea larga que el usuario pidió (status "success", o "error" si falló).
- Estás bloqueado y no puedes continuar sin el usuario (status "error").
- Necesitas una decisión, aprobación o input del usuario (status "waiting").

NO la uses por cada paso, por avances intermedios ni para tareas cortas en las que el usuario está presente.
Escribe un mensaje breve y accionable: qué hiciste o qué necesitas, y dónde (repo/rama/archivo).`

type Input struct {
	Message string `json:"message" jsonschema:"texto de la notificación: qué pasó o qué necesitas del usuario"`
	Status  string `json:"status,omitempty" jsonschema:"success | error | info | waiting (default info)"`
	Title   string `json:"title,omitempty" jsonschema:"título corto opcional"`
	Project string `json:"project,omitempty" jsonschema:"nombre del repo o proyecto"`
	Topic   string `json:"topic,omitempty" jsonschema:"tema del grupo de Telegram; se crea si no existe. Omítelo para usar General"`
	Agent   string `json:"agent,omitempty" jsonschema:"tu nombre de agente: claude-code, opencode, kiro…"`
	Silent  bool   `json:"silent,omitempty" jsonschema:"true para notificar sin sonido"`
}

type Output struct {
	OK        bool `json:"ok"`
	MessageID int  `json:"message_id"`
}

// New regresa el http.Handler para montar en /mcp.
// Stateless: cada POST es independiente, así un reinicio del contenedor no
// invalida las sesiones de los agentes conectados.
func New(svc *notify.Service, version string, log *slog.Logger) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "agent-notify", Version: version}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "notify", Description: toolDescription},
		func(ctx context.Context, _ *mcp.CallToolRequest, in Input) (*mcp.CallToolResult, Output, error) {
			res, err := svc.Notify(ctx, "mcp", notify.Request{
				Message: in.Message, Status: in.Status, Title: in.Title, Project: in.Project,
				Topic: in.Topic, Agent: in.Agent, Silent: in.Silent,
			})
			if err != nil {
				return nil, Output{}, err
			}
			return nil, Output{OK: true, MessageID: res.MessageID}, nil
		})
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, Logger: log})
}
