package database

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"time"

	migrationfiles "github.com/Sen62455/relayctl/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const migrationLockKey int64 = 0x52454c415943544c // "RELAYCTL"

var (
	migrationNamePattern = regexp.MustCompile(`^([0-9]+)_[A-Za-z0-9][A-Za-z0-9._-]*\.sql$`)

	// ErrMigrationsPending indicates that at least one embedded migration has
	// not been applied to the database.
	ErrMigrationsPending = errors.New("database migrations are pending")
	// ErrMigrationChecksum indicates that an applied migration no longer
	// matches the SQL embedded in the current build.
	ErrMigrationChecksum = errors.New("database migration checksum mismatch")
	// ErrUnknownMigration indicates that the database is newer than, or has
	// diverged from, the migrations known to the current build.
	ErrUnknownMigration = errors.New("database contains an unknown migration")
)

const createMigrationsTableSQL = `
CREATE TABLE IF NOT EXISTS public.schema_migrations (
    version bigint PRIMARY KEY CHECK (version > 0),
    checksum text NOT NULL CHECK (checksum ~ '^[0-9a-f]{64}$'),
    applied_at timestamptz NOT NULL DEFAULT now()
)`

type migration struct {
	version  int64
	name     string
	checksum string
	sql      string
}

// Migrator applies and verifies the migrations embedded in the binary.
type Migrator struct {
	pool *pgxpool.Pool
}

// NewMigrator returns a migrator backed by pool.
func NewMigrator(pool *pgxpool.Pool) *Migrator {
	return &Migrator{pool: pool}
}

// Migrate serializes migration work with a session advisory lock. Every
// migration is committed in its own transaction, so a failure never leaves a
// partially applied migration marked as complete.
func (m *Migrator) Migrate(ctx context.Context) (err error) {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	if m == nil || m.pool == nil {
		return fmt.Errorf("acquire migration connection: pool is nil")
	}

	conn, err := m.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLockKey); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	defer func() {
		unlockErr := releaseMigrationLock(conn)
		if err == nil && unlockErr != nil {
			err = unlockErr
		}
	}()

	if _, err := conn.Exec(ctx, createMigrationsTableSQL); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied, err := readAppliedMigrations(ctx, conn)
	if err != nil {
		return err
	}
	if err := validateAppliedMigrations(migrations, applied, false); err != nil {
		return err
	}

	for _, migration := range migrations {
		if _, exists := applied[migration.version]; exists {
			continue
		}
		if err := applyMigration(ctx, conn, migration); err != nil {
			return err
		}
	}

	return nil
}

// Ready checks that schema_migrations exists and every embedded migration has
// been applied with the expected checksum. It never changes database state.
func (m *Migrator) Ready(ctx context.Context) error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	if m == nil || m.pool == nil {
		return fmt.Errorf("check migrations: pool is nil")
	}

	conn, err := m.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire readiness connection: %w", err)
	}
	defer conn.Release()

	var exists bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return fmt.Errorf("locate schema_migrations: %w", err)
	}
	if !exists {
		return ErrMigrationsPending
	}

	applied, err := readAppliedMigrations(ctx, conn)
	if err != nil {
		return err
	}
	return validateAppliedMigrations(migrations, applied, true)
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationfiles.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	result := make([]migration, 0, len(entries))
	versions := make(map[int64]string)
	for _, entry := range entries {
		if entry.IsDir() || !migrationNamePattern.MatchString(entry.Name()) {
			continue
		}
		matches := migrationNamePattern.FindStringSubmatch(entry.Name())
		version, err := strconv.ParseInt(matches[1], 10, 64)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("invalid migration version in %q", entry.Name())
		}
		if previous, exists := versions[version]; exists {
			return nil, fmt.Errorf("duplicate migration version %d in %q and %q", version, previous, entry.Name())
		}

		body, err := fs.ReadFile(migrationfiles.FS, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read embedded migration %q: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(body)
		result = append(result, migration{
			version:  version,
			name:     entry.Name(),
			checksum: fmt.Sprintf("%x", sum),
			sql:      string(body),
		})
		versions[version] = entry.Name()
	}
	if len(result) == 0 {
		return nil, errors.New("no embedded database migrations found")
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].version < result[j].version
	})
	return result, nil
}

func readAppliedMigrations(ctx context.Context, conn *pgxpool.Conn) (map[int64]string, error) {
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM public.schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := make(map[int64]string)
	for rows.Next() {
		var version int64
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[version] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema_migrations: %w", err)
	}
	return applied, nil
}

func validateAppliedMigrations(migrations []migration, applied map[int64]string, requireComplete bool) error {
	expected := make(map[int64]migration, len(migrations))
	for _, migration := range migrations {
		expected[migration.version] = migration
	}

	for version, checksum := range applied {
		migration, exists := expected[version]
		if !exists {
			return fmt.Errorf("%w: version %d", ErrUnknownMigration, version)
		}
		if checksum != migration.checksum {
			return fmt.Errorf("%w: version %d (%s)", ErrMigrationChecksum, version, migration.name)
		}
	}

	if requireComplete {
		for _, migration := range migrations {
			if _, exists := applied[migration.version]; !exists {
				return fmt.Errorf("%w: version %d (%s)", ErrMigrationsPending, migration.version, migration.name)
			}
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *pgxpool.Conn, migration migration) error {
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", migration.name, err)
	}
	defer func() {
		_ = tx.Rollback(context.Background())
	}()
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '5min'`); err != nil {
		return fmt.Errorf("configure migration %s: %w", migration.name, err)
	}

	if _, err := tx.Exec(ctx, migration.sql); err != nil {
		return fmt.Errorf("apply migration %s: %w", migration.name, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO public.schema_migrations (version, checksum) VALUES ($1, $2)`,
		migration.version,
		migration.checksum,
	); err != nil {
		return fmt.Errorf("record migration %s: %w", migration.name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit migration %s: %w", migration.name, err)
	}
	return nil
}

func releaseMigrationLock(conn *pgxpool.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var released bool
	if err := conn.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", migrationLockKey).Scan(&released); err != nil {
		return fmt.Errorf("release migration lock: %w", err)
	}
	if !released {
		return errors.New("release migration lock: lock was not held")
	}
	return nil
}
