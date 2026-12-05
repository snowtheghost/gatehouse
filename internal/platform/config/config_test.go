package config

import (
	"reflect"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("ORDER_HOLD_SECONDS", "")
	t.Setenv("WEBHOOK_RETRY_BASE_SECONDS", "")
	t.Setenv("WEBHOOK_ALLOWED_HOSTS", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.OrderHold != 600*time.Second || c.WebhookRetryBase != 2*time.Second || c.WebhookAllowHosts != nil || c.Addr != ":8080" {
		t.Fatalf("defaults wrong: %+v", c)
	}
}

func TestLoadRejectsBadNumbers(t *testing.T) {
	t.Setenv("ORDER_HOLD_SECONDS", "0")
	if _, err := Load(); err == nil {
		t.Fatal("want error")
	}
}

func TestParseHosts(t *testing.T) {
	got := ParseHosts(" Receiver.Test ,,localhost ")
	if !reflect.DeepEqual(got, []string{"receiver.test", "localhost"}) {
		t.Fatalf("got %v", got)
	}
}
