package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// readOnlyConfig overrides DSN settings on every connection, including later
// pool replacements. An observation CLI must never run application migrations
// or seed data merely to inspect a historical run.
func readOnlyConfig(dsn string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		// Parser errors may contain credentials from the original DSN.
		return nil, fmt.Errorf("invalid PostgreSQL read-only connection configuration")
	}
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	return cfg, nil
}

// OpenReadOnly connects to an existing database without creating it, migrating
// its schema, or seeding rows. PostgreSQL enforces read-only transactions for
// each pooled connection. Callers must supply their own cancellation/deadline.
func OpenReadOnly(ctx context.Context, dsn string) (*DB, error) {
	cfg, err := readOnlyConfig(dsn)
	if err != nil {
		return nil, err
	}
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(4)
	pool.SetConnMaxLifetime(30 * time.Minute)
	pool.SetConnMaxIdleTime(5 * time.Minute)
	if err := pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Network/server errors can contain values copied from the DSN too.
		return nil, fmt.Errorf("connect to existing PostgreSQL database for read-only observation failed")
	}
	return &DB{pool}, nil
}
