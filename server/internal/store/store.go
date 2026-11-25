// SPDX-License-Identifier: Apache-2.0

// Package store opens the coordinator's Postgres pool, applies migrations,
// and runs transactions. Each subsystem package owns its own SQL and
// receives the pool (ADR-0005).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"zentri.dev/zentri/server/migrations"
)

// Open connects a pool and checks that the database answers.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// pgx error text can include the URL, password and all.
		return nil, errors.New("store: ZENTRI_DATABASE_URL is not a valid Postgres URL")
	}
	return OpenConfig(ctx, cfg)
}

// OpenConfig connects a pool from a parsed config.
func OpenConfig(ctx context.Context, cfg *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	return pool, nil
}

// Migrate applies every pending migration. It runs as the schema owner, which
// may differ from the role the coordinator serves with. A Postgres session
// lock keeps two coordinators from migrating at once.
func Migrate(ctx context.Context, url string, log *slog.Logger) error {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return errors.New("store: migration database URL is not a valid Postgres URL")
	}
	db := stdlib.OpenDB(*cfg)
	defer func() { _ = db.Close() }()
	return migrate(ctx, db, log)
}

func migrate(ctx context.Context, db *sql.DB, log *slog.Logger) error {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("store: migration lock: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS,
		goose.WithSessionLocker(locker), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return fmt.Errorf("store: load migrations: %w", err)
	}
	results, err := p.Up(ctx)
	if err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	for _, r := range results {
		log.Info("applied migration", "version", r.Source.Version, "file", r.Source.Path, "duration", r.Duration)
	}
	return nil
}

// NewID returns a new UUIDv7, so IDs sort by creation time.
func NewID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

// Beginner starts transactions. *pgxpool.Pool satisfies it.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// maxAttempts bounds retries of a transaction that lost a deadlock or a
// serialization race. Lock ordering makes both rare, so a few retries are
// enough.
const maxAttempts = 5

// InTx runs fn in a transaction and commits it. A transaction that Postgres
// aborts with a deadlock or serialization failure runs again from the start,
// so fn must not have side effects outside the transaction.
func InTx(ctx context.Context, db Beginner, fn func(pgx.Tx) error) error {
	var err error
	for range maxAttempts {
		err = inTxOnce(ctx, db, fn)
		if !Retryable(err) {
			return err
		}
	}
	return err
}

func inTxOnce(ctx context.Context, db Beginner, fn func(pgx.Tx) error) (err error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Postgres error codes the coordinator handles.
const (
	codeUniqueViolation      = "23505"
	codeSerializationFailure = "40001"
	codeDeadlockDetected     = "40P01"
)

// Retryable reports whether err is a deadlock or serialization failure.
func Retryable(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == codeSerializationFailure || pg.Code == codeDeadlockDetected)
}

// UniqueViolation reports whether err violates the named unique constraint or
// index. An empty name matches any unique violation.
func UniqueViolation(err error, name string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == codeUniqueViolation && (name == "" || pg.ConstraintName == name)
}

// Querier runs statements. *pgxpool.Pool and pgx.Tx satisfy it.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DB is what a service needs from the pool. *pgxpool.Pool satisfies it.
type DB interface {
	Beginner
	Querier
}
