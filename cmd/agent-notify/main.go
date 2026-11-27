// agent-notify: servicio de notificaciones de agentes vía Telegram.
//
//	agent-notify serve        levanta HTTP (/healthz, /notify, /mcp)
//	agent-notify whoami       lista chats/threads de getUpdates (setup de TELEGRAM_CHAT_ID)
//	agent-notify healthcheck  GET /healthz local; exit 0/1 (HEALTHCHECK de Docker)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"text/tabwriter"
	"time"

	"agent-notify/internal/config"
	"agent-notify/internal/httpapi"
	"agent-notify/internal/mcpserver"
	"agent-notify/internal/notify"
	"agent-notify/internal/store"
	"agent-notify/internal/telegram"
)

var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg, err := config.Load()
	if err != nil {
		fatal(log, err)
	}
	switch cmd {
	case "serve":
		err = serve(cfg, log)
	case "whoami":
		err = whoami(cfg)
	case "healthcheck":
		err = healthcheck(cfg)
	case "version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("subcomando desconocido %q (serve | whoami | healthcheck | version)", cmd)
	}
	if err != nil {
		fatal(log, err)
	}
}

func fatal(log *slog.Logger, err error) {
	log.Error("fatal", "error", err.Error())
	os.Exit(1)
}

func serve(cfg config.Config, log *slog.Logger) error {
	if err := cfg.ValidateServe(); err != nil {
		return err
	}
	topics, err := store.Open(filepath.Join(cfg.DataDir, "topics.json"))
	if err != nil {
		return err
	}
	tg := telegram.New(cfg.APIBase, cfg.BotToken, log)
	svc := notify.NewService(tg, topics, cfg.ChatID, log)
	handler := httpapi.New(svc, cfg.APIToken, mcpserver.New(svc, version, log), log)

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second, // envío con reintentos (3×10 s + esperas)
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr, "version", version, "api_base", cfg.APIBase)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func whoami(cfg config.Config) error {
	if cfg.BotToken == "" {
		return errors.New("falta TELEGRAM_BOT_TOKEN en .env")
	}
	tg := telegram.New(cfg.APIBase, cfg.BotToken, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ups, err := tg.GetUpdates(ctx)
	if err != nil {
		return err
	}

	type row struct {
		chat   telegram.Chat
		thread int
	}
	seen := map[[2]int64]bool{}
	var rows []row
	add := func(c *telegram.Chat, thread int) {
		if c == nil {
			return
		}
		k := [2]int64{c.ID, int64(thread)}
		if !seen[k] {
			seen[k] = true
			rows = append(rows, row{*c, thread})
		}
	}
	for _, u := range ups {
		for _, m := range []*telegram.Message{u.Message, u.EditedMessage, u.ChannelPost} {
			if m != nil {
				add(m.Chat, m.MessageThreadID)
			}
		}
		if u.MyChatMember != nil {
			add(u.MyChatMember.Chat, 0)
		}
	}

	if len(rows) == 0 {
		fmt.Println("No hay updates recientes. Menciona a @syneto_lab_bot en el grupo (Telegram los guarda 24 h) y vuelve a correr whoami.")
		fmt.Println("Si el bot tiene privacy mode activo, la mención explícita (@bot) es necesaria.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CHAT_ID\tTITLE\tTYPE\tTHREAD_ID")
	for _, r := range rows {
		th := "-"
		if r.thread != 0 {
			th = fmt.Sprint(r.thread)
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", r.chat.ID, r.chat.Title, r.chat.Type, th)
	}
	tw.Flush()
	fmt.Println("\nCopia el CHAT_ID del supergrupo (empieza con -100) a TELEGRAM_CHAT_ID en .env.")
	return nil
}

func healthcheck(cfg config.Config) error {
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", cfg.Port))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	return nil
}
