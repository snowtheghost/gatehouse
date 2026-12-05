// Package config reads the app's settings from the environment, with safe defaults.
// No secrets live in code: database settings come from the environment. DATABASE_URL may
// be empty, in which case pgx reads the standard PGHOST, PGUSER, PGPASSWORD, PGDATABASE,
// PGSSLMODE variables (compose sets those, so the password never sits inside a URL).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr              string        // listen address, default :8080
	DatabaseURL       string        // optional; empty means use the PG* variables
	DBMaxConns        int32         // pool size, default 40
	OrderHold         time.Duration // ORDER_HOLD_SECONDS, default 600
	WebhookRetryBase  time.Duration // WEBHOOK_RETRY_BASE_SECONDS, default 2
	WebhookAllowHosts []string      // WEBHOOK_ALLOWED_HOSTS, lowercased, comma-separated
}

// Load reads the environment.
func Load() (Config, error) {
	c := Config{Addr: env("ADDR", ":8080"), DatabaseURL: os.Getenv("DATABASE_URL")}
	n, err := positiveInt("DB_MAX_CONNS", 40)
	if err != nil {
		return c, err
	}
	c.DBMaxConns = int32(n)
	if n, err = positiveInt("ORDER_HOLD_SECONDS", 600); err != nil {
		return c, err
	}
	c.OrderHold = time.Duration(n) * time.Second
	if n, err = positiveInt("WEBHOOK_RETRY_BASE_SECONDS", 2); err != nil {
		return c, err
	}
	c.WebhookRetryBase = time.Duration(n) * time.Second
	c.WebhookAllowHosts = ParseHosts(os.Getenv("WEBHOOK_ALLOWED_HOSTS"))
	return c, nil
}

// ParseHosts splits a comma-separated host list, trimming spaces, lowercasing, dropping empties.
func ParseHosts(s string) []string {
	var out []string
	for _, h := range strings.Split(s, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func positiveInt(k string, def int) (int, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive integer", k)
	}
	return n, nil
}
