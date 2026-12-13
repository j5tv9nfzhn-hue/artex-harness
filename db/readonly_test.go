package db

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestReadOnlyConfigOverridesWritableDSN(t *testing.T) {
	for _, dsn := range []string{
		"postgres://reader:synthetic-secret@127.0.0.1/archive?sslmode=disable",
		"postgres://reader:synthetic-secret@127.0.0.1/archive?default_transaction_read_only=off",
		"host=127.0.0.1 user=reader password=synthetic-secret dbname=archive default_transaction_read_only=off",
	} {
		cfg, err := readOnlyConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RuntimeParams["default_transaction_read_only"] != "on" || cfg.Database != "archive" {
			t.Fatal("read-only connection configuration was not enforced")
		}
	}
}

func TestOpenReadOnlyCanceledWithoutDatabase(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	conn, err := OpenReadOnly(ctx, "postgres://reader:synthetic-secret@127.0.0.1:1/archive?sslmode=disable")
	if conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("connection=%v err=%v", conn, err)
	}
}

func TestReadOnlyConfigDoesNotExposeCredentials(t *testing.T) {
	_, err := readOnlyConfig("postgres://reader:synthetic-secret@127.0.0.1/archive?port=invalid")
	if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatalf("expected sanitized parse error, got %v", err)
	}
}
