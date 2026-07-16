package database

import (
	"errors"
	"strings"
	"testing"
)

func TestLoadMigrations(t *testing.T) {
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatalf("loadMigrations() error = %v", err)
	}

	expected := map[int64]string{
		1: "001_initial.sql",
		2: "002_master_key_verifier.sql",
		3: "003_sub2api_collection.sql",
		4: "004_newapi_collection.sql",
		5: "005_cliproxyapi_collection.sql",
		6: "006_monitoring_queries.sql",
		7: "007_usage_breakdown_queries.sql",
	}
	seen := make(map[int64]bool, len(migrations))
	for index, migration := range migrations {
		if index > 0 && migration.version <= migrations[index-1].version {
			t.Errorf("migrations are not ordered: version %d follows %d", migration.version, migrations[index-1].version)
		}
		if name, ok := expected[migration.version]; ok {
			seen[migration.version] = true
			if migration.name != name {
				t.Errorf("migration %d name = %q, want %q", migration.version, migration.name, name)
			}
		}
		if len(migration.checksum) != sha256HexLength {
			t.Errorf("migration %d checksum length = %d, want %d", migration.version, len(migration.checksum), sha256HexLength)
		}
		for _, forbidden := range []string{"CREATE EXTENSION", "BEGIN;", "COMMIT;"} {
			if strings.Contains(strings.ToUpper(migration.sql), forbidden) {
				t.Errorf("migration %d contains transaction-owned statement %q", migration.version, forbidden)
			}
		}
	}
	for version, name := range expected {
		if !seen[version] {
			t.Errorf("missing migration %d (%s)", version, name)
		}
	}
}

func TestValidateAppliedMigrations(t *testing.T) {
	migrations := []migration{{version: 1, name: "001_initial.sql", checksum: "expected"}}

	tests := []struct {
		name            string
		applied         map[int64]string
		requireComplete bool
		wantErr         error
	}{
		{name: "complete", applied: map[int64]string{1: "expected"}, requireComplete: true},
		{name: "pending", applied: map[int64]string{}, requireComplete: true, wantErr: ErrMigrationsPending},
		{name: "pending allowed while migrating", applied: map[int64]string{}, requireComplete: false},
		{name: "changed checksum", applied: map[int64]string{1: "changed"}, wantErr: ErrMigrationChecksum},
		{name: "unknown version", applied: map[int64]string{2: "unknown"}, wantErr: ErrUnknownMigration},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateAppliedMigrations(migrations, test.applied, test.requireComplete)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("validateAppliedMigrations() error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

const sha256HexLength = 64
