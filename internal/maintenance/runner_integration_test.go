package maintenance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/database"
	"github.com/Sen62455/relayctl/internal/store"
)

func TestPostgresBackupAndRestoreDrillIntegration(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	postgresBin := os.Getenv("APIM_TEST_POSTGRES_BIN")
	if databaseURL == "" || postgresBin == "" {
		t.Skip("APIM_TEST_DATABASE_URL and APIM_TEST_POSTGRES_BIN are required")
	}
	backupDatabaseURL := strings.TrimSpace(os.Getenv("APIM_TEST_BACKUP_DATABASE_URL"))
	if backupDatabaseURL == "" {
		backupDatabaseURL = databaseURL
	}
	verifyDatabaseURL := strings.TrimSpace(os.Getenv("APIM_TEST_BACKUP_VERIFY_DATABASE_URL"))
	if verifyDatabaseURL == "" {
		verifyDatabaseURL = databaseURL
	}
	restoreRole := strings.TrimSpace(os.Getenv("APIM_TEST_BACKUP_RESTORE_ROLE"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	db, err := database.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	backupDirectory := t.TempDir()
	runner, err := New(store.NewPostgres(db.Pool()), Config{
		DatabaseURL: backupDatabaseURL, VerifyDatabaseURL: verifyDatabaseURL, RestoreRole: restoreRole,
		BackupDirectory: backupDirectory,
		PGDumpPath:      filepath.Join(postgresBin, "pg_dump.exe"), PGRestorePath: filepath.Join(postgresBin, "pg_restore.exe"),
		PSQLPath: filepath.Join(postgresBin, "psql.exe"), CreateDBPath: filepath.Join(postgresBin, "createdb.exe"),
		DropDBPath: filepath.Join(postgresBin, "dropdb.exe"), RestoreDrillEnabled: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := runner.Backup(ctx)
	if err != nil || backup.Status != "succeeded" || backup.ArtifactBytes == nil || *backup.ArtifactBytes == 0 {
		t.Fatalf("backup=%+v err=%v", backup, err)
	}
	manifestPath := filepath.Join(backupDirectory, strings.TrimSuffix(backup.ArtifactName, ".dump")+".manifest.json")
	manifestBody, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest backupManifest
	if err := json.Unmarshal(manifestBody, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.RestoreRole != restoreRole {
		t.Fatalf("manifest restore role=%q want=%q", manifest.RestoreRole, restoreRole)
	}
	drill, err := runner.RestoreDrill(ctx)
	if err != nil || drill.Status != "succeeded" || drill.Result["isolatedDatabaseRemoved"] != true {
		t.Fatalf("restore drill=%+v err=%v", drill, err)
	}
}
