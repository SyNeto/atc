// Package config lee la configuración del entorno.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	DefaultPort    = 8787
	DefaultAPIBase = "https://api.telegram.org"
	DefaultDataDir = "/data"
)

type Config struct {
	BotToken string
	ChatID   string
	APIToken string
	Port     int
	APIBase  string
	DataDir  string
}

// Load lee el entorno. No valida campos obligatorios: eso depende del subcomando.
func Load() (Config, error) {
	c := Config{
		BotToken: strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		ChatID:   strings.TrimSpace(os.Getenv("TELEGRAM_CHAT_ID")),
		APIToken: strings.TrimSpace(os.Getenv("NOTIFY_API_TOKEN")),
		Port:     DefaultPort,
		APIBase:  strings.TrimRight(strings.TrimSpace(os.Getenv("TELEGRAM_API_BASE")), "/"),
		DataDir:  strings.TrimSpace(os.Getenv("DATA_DIR")),
	}
	if c.APIBase == "" {
		c.APIBase = DefaultAPIBase
	}
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir
	}
	if p := strings.TrimSpace(os.Getenv("NOTIFY_PORT")); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return c, fmt.Errorf("NOTIFY_PORT inválido: %q", p)
		}
		c.Port = n
	}
	return c, nil
}

// ValidateServe exige todo lo necesario para levantar el servicio.
func (c Config) ValidateServe() error {
	var errs []error
	if c.BotToken == "" {
		errs = append(errs, errors.New("falta TELEGRAM_BOT_TOKEN"))
	}
	if c.ChatID == "" {
		errs = append(errs, errors.New("falta TELEGRAM_CHAT_ID (obténlo con el subcomando whoami)"))
	} else if _, err := strconv.ParseInt(c.ChatID, 10, 64); err != nil {
		errs = append(errs, errors.New("TELEGRAM_CHAT_ID debe ser numérico (ej. -100…)"))
	}
	if c.APIToken == "" {
		errs = append(errs, errors.New("falta NOTIFY_API_TOKEN (genera uno con: openssl rand -hex 32)"))
	} else if len(c.APIToken) < 32 {
		errs = append(errs, errors.New("NOTIFY_API_TOKEN es demasiado corto (mínimo 32 caracteres)"))
	}
	return errors.Join(errs...)
}
