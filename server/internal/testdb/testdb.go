// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Package testdb gives integration tests a fresh, migrated Postgres
// database. Tests run only with the integration build tag and
// ZENTRI_TEST_DATABASE_URL set to a superuser URL, for example the
// pgvector/pgvector:pg16 container that `make test-integration` documents.
// Without the variable, every test that asks for a database skips.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zentri.dev/zentri/server/internal/store"
)

// EnvURL names the variable that points the tests at Postgres.
const EnvURL = "ZENTRI_TEST_DATABASE_URL"

// DB is one throwaway database.
type DB struct {
	// Owner connects as the schema owner, a superuser. Tests use it to set
	// up what the API cannot and to tamper with rows.
	Owner *pgxpool.Pool
	// App connects with only the zentri_app grants, like the coordinator
	// does in production (ADR-0005).
	App *pgxpool.Pool
	// URL is the owner's URL for this database.
	URL string
	// Name is the database name.
	Name string
}

// New creates a database, migrates it, and drops it when the test ends.
func New(t testing.TB) *DB {
	t.Helper()
	base := os.Getenv(EnvURL)
	if base == "" {
		t.Skip(EnvURL + " is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatalf("%s must be a postgres:// URL", EnvURL)
	}
	name := "zentri_test_" + randomHex(t, 8)

	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect to %s: %v", EnvURL, redact(err, u))
	}
	defer func() { _ = admin.Close(context.Background()) }()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() { drop(t, base, name) })

	u.Path = "/" + name
	dbURL := u.String()
	if err := store.Migrate(ctx, dbURL, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	owner, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open owner pool: %v", err)
	}
	t.Cleanup(owner.Close)

	db := &DB{Owner: owner, URL: dbURL, Name: name}
	db.App = db.AppPool(t)
	return db
}

// AppPool opens another pool on the database with only the zentri_app
// grants, as a second coordinator on the same database would. It closes
// when the test ends.
func (db *DB) AppPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(db.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	cfg.MaxConns = 32
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET ROLE zentri_app")
		return err
	}
	app, err := store.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open app pool: %v", err)
	}
	t.Cleanup(app.Close)
	return app
}

func drop(t testing.TB, base, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Errorf("drop %s: connect: %v", name, err)
		return
	}
	defer func() { _ = admin.Close(context.Background()) }()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		t.Errorf("drop %s: %v", name, err)
	}
}

func randomHex(t testing.TB, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// redact keeps the password out of test output.
type redacted struct{ msg string }

func (r redacted) Error() string { return r.msg }

func redact(err error, u *url.URL) error {
	msg := err.Error()
	if pw, ok := u.User.Password(); ok && pw != "" {
		msg = strings.ReplaceAll(msg, pw, "xxxxx")
	}
	return redacted{msg}
}
