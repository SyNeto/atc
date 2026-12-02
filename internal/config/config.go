// Package config lee la configuración del entorno.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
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

	AllowedUserIDs map[int64]bool
	PollMode       string
	PollWait       time.Duration
	PollInterval   time.Duration
	QuestionTTL    time.Duration
	QuestionMaxTTL time.Duration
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
	c.AllowedUserIDs = map[int64]bool{}
	for _, f := range strings.FieldsFunc(os.Getenv("TELEGRAM_ALLOWED_USER_IDS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		id, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			return c, fmt.Errorf("TELEGRAM_ALLOWED_USER_IDS: %q no es un id numérico", f)
		}
		c.AllowedUserIDs[id] = true
	}

	c.PollMode = strings.TrimSpace(os.Getenv("POLL_MODE"))
	if c.PollMode == "" {
		c.PollMode = "on-demand"
	}
	if c.PollMode != "on-demand" && c.PollMode != "always" && c.PollMode != "off" {
		return c, fmt.Errorf("POLL_MODE debe ser on-demand, always u off (es %q)", c.PollMode)
	}
	var err error
	if c.PollWait, err = seconds("POLL_WAIT_SECONDS", 50, 0, 50); err != nil {
		return c, err
	}
	if c.PollInterval, err = seconds("POLL_INTERVAL_SECONDS", 0, 0, 3600); err != nil {
		return c, err
	}
	if c.QuestionTTL, err = seconds("QUESTION_TTL_SECONDS", 3600, 30, 86400); err != nil {
		return c, err
	}
	c.QuestionMaxTTL = 24 * time.Hour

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

func seconds(name string, def, lo, hi int) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return time.Duration(def) * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s debe ser un entero entre %d y %d (es %q)", name, lo, hi, v)
	}
	return time.Duration(n) * time.Second, nil
}
