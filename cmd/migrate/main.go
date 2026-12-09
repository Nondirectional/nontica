// Command migrate applies the embedded SQL migrations in filename order.
//
// Usage:
//
//	go run ./cmd/migrate              # apply every pending *.up.sql
//	go run ./cmd/migrate -down        # roll back the latest applied migration
//	go run ./cmd/migrate -dsn <url>   # override DATABASE_URL
//
// Applied versions are recorded in schema_migrations(version, applied_at), so
// re-running is idempotent.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	// Embed the IANA tz database: the prod image (alpine:3.22) has no
	// tzdata package and the binary is built CGO_ENABLED=0, so without this
	// time.LoadLocation fails in the container for any non-UTC zone.
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"

	"nontica/internal/version"
	"nontica/pkg/db/migrations"
)

func main() {
	// --version / -v 在 flag.Parse / 读 env 之前处理，与 nontica-server 同规
	// （design §2.3）：版本核对不能依赖 DATABASE_URL。
	if version.IsVersionFlag(os.Args[1:]) {
		fmt.Println(version.Line("nontica-migrate"))
		return
	}
	var (
		dsn  = flag.String("dsn", "", "PostgreSQL DSN (defaults to $DATABASE_URL)")
		down = flag.Bool("down", false, "roll back the most recently applied migration")
	)
	flag.Parse()

	if *dsn == "" {
		*dsn = os.Getenv("DATABASE_URL")
	}
	if *dsn == "" {
		log.Fatal("DATABASE_URL or -dsn is required")
	}

	if err := run(context.Background(), *dsn, *down); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dsn string, down bool) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	const createTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`
	if _, err := conn.Exec(ctx, createTable); err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}

	if down {
		return migrateDown(ctx, conn)
	}
	return migrateUp(ctx, conn)
}

func migrateUp(ctx context.Context, conn *pgx.Conn) error {
	versions, err := embeddedVersions()
	if err != nil {
		return err
	}
	applied, err := appliedVersions(ctx, conn)
	if err != nil {
		return err
	}

	for _, version := range versions {
		if applied[version] {
			continue
		}
		body, err := migrations.FS.ReadFile(version + ".up.sql")
		if err != nil {
			return fmt.Errorf("read migration %s: %w", version, err)
		}
		if err := inTx(ctx, conn, string(body), func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version)
			return err
		}); err != nil {
			return fmt.Errorf("apply %s: %w", version, err)
		}
		log.Printf("applied %s", version)
	}
	return nil
}

func migrateDown(ctx context.Context, conn *pgx.Conn) error {
	var version string
	err := conn.QueryRow(ctx,
		`SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		log.Print("nothing to roll back")
		return nil
	}
	if err != nil {
		return fmt.Errorf("read latest version: %w", err)
	}

	body, err := migrations.FS.ReadFile(version + ".down.sql")
	if err != nil {
		return fmt.Errorf("read down migration %s: %w", version, err)
	}
	if err := inTx(ctx, conn, string(body), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM schema_migrations WHERE version = $1`, version)
		return err
	}); err != nil {
		return fmt.Errorf("roll back %s: %w", version, err)
	}
	log.Printf("rolled back %s", version)
	return nil
}

// inTx runs a multi-statement migration body and bookkeeping update atomically.
// pgx sends the body through the simple protocol because no arguments are
// bound, which is what permits several statements per file.
func inTx(ctx context.Context, conn *pgx.Conn, body string, bookkeeping func(pgx.Tx) error) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	if _, err := tx.Exec(ctx, body); err != nil {
		return err
	}
	if err := bookkeeping(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func appliedVersions(ctx context.Context, conn *pgx.Conn) (map[string]bool, error) {
	rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("list applied versions: %w", err)
	}
	defer rows.Close()

	applied := make(map[string]bool)
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}
	return applied, rows.Err()
}

func embeddedVersions() ([]string, error) {
	entries, err := migrations.FS.ReadDir(".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".up.sql") {
			continue
		}
		versions = append(versions, strings.TrimSuffix(entry.Name(), ".up.sql"))
	}
	if len(versions) == 0 {
		return nil, errors.New("no migrations embedded")
	}
	sort.Strings(versions)
	return versions, nil
}
