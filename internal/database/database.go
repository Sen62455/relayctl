// Package database configures PostgreSQL and applies RelayCtl schema migrations.
package database

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultMaxConns = int32(10)
	defaultMinConns = int32(1)
)

// Database owns the application's PostgreSQL connection pool and migrator.
type Database struct {
	pool     *pgxpool.Pool
	migrator *Migrator
}

// Open creates and verifies a PostgreSQL connection pool using conservative
// defaults suitable for a single RelayCtl process.
func Open(ctx context.Context, databaseURL string) (*Database, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}

	config.MaxConns = defaultMaxConns
	config.MinConns = defaultMinConns
	config.MaxConnIdleTime = 5 * time.Minute
	config.MaxConnLifetime = time.Hour
	config.ConnConfig.ConnectTimeout = 5 * time.Second
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = make(map[string]string)
	}
	config.ConnConfig.RuntimeParams["application_name"] = "relayctl"
	config.ConnConfig.RuntimeParams["statement_timeout"] = "15s"
	config.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = "30s"
	config.ConnConfig.RuntimeParams["timezone"] = "UTC"
	// pg_catalog remains implicitly searched first; public is the target schema
	// for unqualified application DDL and queries.
	config.ConnConfig.RuntimeParams["search_path"] = "public"

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	database := New(pool)
	if err := database.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return database, nil
}

// New wraps an existing pool. The caller transfers responsibility for closing
// the pool to the returned Database.
func New(pool *pgxpool.Pool) *Database {
	return &Database{
		pool:     pool,
		migrator: NewMigrator(pool),
	}
}

// Pool exposes the underlying pool for repositories and transactional work.
func (d *Database) Pool() *pgxpool.Pool {
	return d.pool
}

// Ping verifies that PostgreSQL accepts a query on the pool.
func (d *Database) Ping(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return fmt.Errorf("ping database: pool is nil")
	}
	if err := d.pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// Migrate applies all pending embedded migrations.
func (d *Database) Migrate(ctx context.Context) error {
	if d == nil || d.migrator == nil {
		return fmt.Errorf("migrate database: migrator is nil")
	}
	return d.migrator.Migrate(ctx)
}

// Ready verifies both connectivity and that the database schema exactly
// matches the migrations embedded in this build.
func (d *Database) Ready(ctx context.Context) error {
	if err := d.Ping(ctx); err != nil {
		return err
	}
	if err := d.migrator.Ready(ctx); err != nil {
		return fmt.Errorf("database readiness: %w", err)
	}
	return nil
}

// Close releases all connections held by the pool.
func (d *Database) Close() {
	if d != nil && d.pool != nil {
		d.pool.Close()
	}
}
