package maintenance

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

type memoryRecorder struct {
	runs map[string]domain.MaintenanceRun
}

func (m *memoryRecorder) CreateMaintenanceRun(_ context.Context, run domain.MaintenanceRun) error {
	if m.runs == nil {
		m.runs = map[string]domain.MaintenanceRun{}
	}
	m.runs[run.ID] = run
	return nil
}

func (m *memoryRecorder) CompleteMaintenanceRun(_ context.Context, run domain.MaintenanceRun) error {
	m.runs[run.ID] = run
	return nil
}

func TestConnectionDetailsRemovesPassword(t *testing.T) {
	connection, password, database, err := connectionDetails("postgres://relayctl:secret@127.0.0.1:5432/relayctl?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if password != "secret" || database != "relayctl" || connection != "postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable" {
		t.Fatalf("unexpected connection details: %q %q %q", connection, password, database)
	}
}

func TestMaintenanceDatabaseConfigDefaultsAndRoleValidation(t *testing.T) {
	databaseURL := "postgres://relayctl:secret@127.0.0.1:5432/relayctl?sslmode=disable"
	runner, err := New(&memoryRecorder{}, Config{
		DatabaseURL: databaseURL, BackupDirectory: t.TempDir(), RestoreRole: " relayctl_app ",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runner.config.VerifyDatabaseURL != databaseURL || runner.config.RestoreRole != "relayctl_app" {
		t.Fatalf("unexpected normalized config: %+v", runner.config)
	}
	verifyURL := "postgres://relayctl_app:app-secret@127.0.0.1:5432/relayctl?sslmode=disable"
	runner, err = New(&memoryRecorder{}, Config{
		DatabaseURL: databaseURL, VerifyDatabaseURL: verifyURL, BackupDirectory: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runner.config.VerifyDatabaseURL != verifyURL {
		t.Fatalf("verify URL=%q", runner.config.VerifyDatabaseURL)
	}
	invalidRoles := []string{"RelayCtl", "relay-ctl", "1relayctl", "relayctl.role", strings.Repeat("r", 64), "relayctl;set role owner"}
	for _, role := range invalidRoles {
		t.Run(role, func(t *testing.T) {
			_, err := New(&memoryRecorder{}, Config{
				DatabaseURL: databaseURL, BackupDirectory: t.TempDir(), RestoreRole: role,
			}, nil)
			if err == nil {
				t.Fatal("invalid restore role was accepted")
			}
		})
	}
}

func TestRestoreRoleCommandArguments(t *testing.T) {
	createWithoutRole := []string{"--maintenance-db=postgres://backup@db/postgres", "relayctl_restore_1"}
	if actual := createDatabaseArguments("postgres://backup@db/postgres", "relayctl_restore_1", ""); !slices.Equal(actual, createWithoutRole) {
		t.Fatalf("createdb arguments without role=%v", actual)
	}
	createWithRole := []string{"--maintenance-db=postgres://backup@db/postgres", "--owner=relayctl_app", "relayctl_restore_1"}
	if actual := createDatabaseArguments("postgres://backup@db/postgres", "relayctl_restore_1", "relayctl_app"); !slices.Equal(actual, createWithRole) {
		t.Fatalf("createdb arguments with role=%v", actual)
	}
	restoreWithoutRole := []string{"--dbname=postgres://backup@db/relayctl_restore_1", "--no-owner", "--no-privileges", "backup.dump"}
	if actual := restoreDatabaseArguments("postgres://backup@db/relayctl_restore_1", "backup.dump", ""); !slices.Equal(actual, restoreWithoutRole) {
		t.Fatalf("pg_restore arguments without role=%v", actual)
	}
	restoreWithRole := []string{"--dbname=postgres://backup@db/relayctl_restore_1", "--no-owner", "--no-privileges", "--role=relayctl_app", "backup.dump"}
	if actual := restoreDatabaseArguments("postgres://backup@db/relayctl_restore_1", "backup.dump", "relayctl_app"); !slices.Equal(actual, restoreWithRole) {
		t.Fatalf("pg_restore arguments with role=%v", actual)
	}
}

func TestBackupRetentionPreservesMinimumAndRejectsUnownedFiles(t *testing.T) {
	root := t.TempDir()
	runner, err := New(&memoryRecorder{}, Config{
		DatabaseURL:     "postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable",
		BackupDirectory: root, BackupRetentionDays: 10, MinimumBackups: 2,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 16, 0, 0, 0, 0, time.UTC)
	runner.now = func() time.Time { return now }
	for index, age := range []int{1, 2, 20, 30} {
		created := now.AddDate(0, 0, -age)
		stem := "relayctl-" + created.Format("20060102T150405000Z")
		archive := stem + ".dump"
		manifest := stem + ".manifest.json"
		if err := os.WriteFile(filepath.Join(root, archive), []byte("archive"), 0o600); err != nil {
			t.Fatal(err)
		}
		value := backupManifest{SchemaVersion: 1, Kind: "relayctl-postgresql-backup", CreatedAt: created, CompletedAt: created, ArchiveFile: archive, SHA256: string(make([]byte, 64))}
		if err := writeJSONFile(filepath.Join(root, manifest), value, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = index
	}
	unowned := filepath.Join(root, "do-not-delete.txt")
	if err := os.WriteFile(unowned, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runner.applyBackupRetention(); err != nil {
		t.Fatal(err)
	}
	entries, err := runner.readManifests()
	if err != nil || len(entries) != 2 {
		t.Fatalf("retained manifests=%d err=%v", len(entries), err)
	}
	if _, err := os.Stat(unowned); err != nil {
		t.Fatal("retention removed an unowned file")
	}
}

func TestCompareSemanticVersionDatabaseURLName(t *testing.T) {
	value, err := databaseURLWithName("postgres://relayctl@db:5432/relayctl?sslmode=disable", "restore_test")
	if err != nil || value != "postgres://relayctl@db:5432/restore_test?sslmode=disable" {
		t.Fatalf("value=%q err=%v", value, err)
	}
}
