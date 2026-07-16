package maintenance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	defaultBackupInterval       = 24 * time.Hour
	defaultRestoreDrillInterval = 7 * 24 * time.Hour
	defaultCommandTimeout       = 30 * time.Minute
	initialRunDelay             = 30 * time.Second
)

var (
	archiveNamePattern  = regexp.MustCompile(`^relayctl-[0-9]{8}T[0-9]{9}Z\.dump$`)
	manifestNamePattern = regexp.MustCompile(`^relayctl-[0-9]{8}T[0-9]{9}Z\.manifest\.json$`)
	postgresRolePattern = regexp.MustCompile(`^[a-z_][a-z0-9_$]{0,62}$`)
)

type Recorder interface {
	CreateMaintenanceRun(context.Context, domain.MaintenanceRun) error
	CompleteMaintenanceRun(context.Context, domain.MaintenanceRun) error
}

type Config struct {
	DatabaseURL          string
	VerifyDatabaseURL    string
	RestoreRole          string
	BackupDirectory      string
	PGDumpPath           string
	PGRestorePath        string
	PSQLPath             string
	CreateDBPath         string
	DropDBPath           string
	BackupInterval       time.Duration
	RestoreDrillInterval time.Duration
	BackupRetentionDays  int
	RestoreReportDays    int
	MinimumBackups       int
	CommandTimeout       time.Duration
	RestoreDrillEnabled  bool
}

type Runner struct {
	recorder Recorder
	logger   *slog.Logger
	config   Config
	now      func() time.Time
}

type backupManifest struct {
	SchemaVersion  int       `json:"schemaVersion"`
	Kind           string    `json:"kind"`
	CreatedAt      time.Time `json:"createdAt"`
	CompletedAt    time.Time `json:"completedAt"`
	ArchiveFile    string    `json:"archiveFile"`
	ArchiveFormat  string    `json:"archiveFormat"`
	SizeBytes      int64     `json:"sizeBytes"`
	SHA256         string    `json:"sha256"`
	DatabaseName   string    `json:"databaseName"`
	RestoreRole    string    `json:"restoreRole,omitempty"`
	RetentionDays  int       `json:"retentionDays"`
	MinimumBackups int       `json:"minimumBackups"`
	Application    string    `json:"application"`
}

type restoreDrillReport struct {
	SchemaVersion           int       `json:"schemaVersion"`
	Kind                    string    `json:"kind"`
	StartedAt               time.Time `json:"startedAt"`
	CompletedAt             time.Time `json:"completedAt"`
	Succeeded               bool      `json:"succeeded"`
	SourceArchive           string    `json:"sourceArchive"`
	SourceSHA256            string    `json:"sourceSha256"`
	IsolatedDatabaseRemoved bool      `json:"isolatedDatabaseRemoved"`
	MigrationCount          int64     `json:"migrationCount"`
	LatestMigration         int64     `json:"latestMigration"`
	PublicTableCount        int64     `json:"publicTableCount"`
	ErrorCode               string    `json:"errorCode,omitempty"`
}

func New(recorder Recorder, config Config, logger *slog.Logger) (*Runner, error) {
	if recorder == nil {
		return nil, errors.New("maintenance recorder is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	config.DatabaseURL = strings.TrimSpace(config.DatabaseURL)
	if _, _, _, err := connectionDetails(config.DatabaseURL); err != nil {
		return nil, err
	}
	config.VerifyDatabaseURL = strings.TrimSpace(config.VerifyDatabaseURL)
	if config.VerifyDatabaseURL == "" {
		config.VerifyDatabaseURL = config.DatabaseURL
	}
	if _, _, _, err := connectionDetails(config.VerifyDatabaseURL); err != nil {
		return nil, fmt.Errorf("verify database URL: %w", err)
	}
	config.RestoreRole = strings.TrimSpace(config.RestoreRole)
	if config.RestoreRole != "" && !postgresRolePattern.MatchString(config.RestoreRole) {
		return nil, errors.New("restore role must be a lowercase PostgreSQL identifier of at most 63 bytes")
	}
	if strings.TrimSpace(config.BackupDirectory) == "" {
		return nil, errors.New("backup directory is required")
	}
	root, err := filepath.Abs(config.BackupDirectory)
	if err != nil {
		return nil, fmt.Errorf("resolve backup directory: %w", err)
	}
	config.BackupDirectory = filepath.Clean(root)
	if config.BackupInterval == 0 {
		config.BackupInterval = defaultBackupInterval
	}
	if config.BackupInterval < time.Hour || config.BackupInterval > 30*24*time.Hour {
		return nil, errors.New("backup interval must be between one hour and 30 days")
	}
	if config.RestoreDrillInterval == 0 {
		config.RestoreDrillInterval = defaultRestoreDrillInterval
	}
	if config.RestoreDrillInterval < 24*time.Hour || config.RestoreDrillInterval > 90*24*time.Hour {
		return nil, errors.New("restore drill interval must be between one and 90 days")
	}
	if config.BackupRetentionDays == 0 {
		config.BackupRetentionDays = 30
	}
	if config.BackupRetentionDays < 1 || config.BackupRetentionDays > 3650 {
		return nil, errors.New("backup retention days must be between 1 and 3650")
	}
	if config.RestoreReportDays == 0 {
		config.RestoreReportDays = 90
	}
	if config.RestoreReportDays < 1 || config.RestoreReportDays > 3650 {
		return nil, errors.New("restore report retention days must be between 1 and 3650")
	}
	if config.MinimumBackups == 0 {
		config.MinimumBackups = 7
	}
	if config.MinimumBackups < 1 || config.MinimumBackups > 1000 {
		return nil, errors.New("minimum backups must be between 1 and 1000")
	}
	if config.CommandTimeout == 0 {
		config.CommandTimeout = defaultCommandTimeout
	}
	if config.CommandTimeout < time.Minute || config.CommandTimeout > 2*time.Hour {
		return nil, errors.New("maintenance command timeout must be between one minute and two hours")
	}
	config.PGDumpPath = executableOr(config.PGDumpPath, "pg_dump")
	config.PGRestorePath = executableOr(config.PGRestorePath, "pg_restore")
	config.PSQLPath = executableOr(config.PSQLPath, "psql")
	config.CreateDBPath = executableOr(config.CreateDBPath, "createdb")
	config.DropDBPath = executableOr(config.DropDBPath, "dropdb")
	return &Runner{recorder: recorder, logger: logger, config: config, now: func() time.Time { return time.Now().UTC() }}, nil
}

func (r *Runner) Run(ctx context.Context) error {
	if err := os.MkdirAll(r.config.BackupDirectory, 0o700); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}
	backupTimer := time.NewTimer(r.nextBackupDelay())
	defer backupTimer.Stop()
	var drillTimer *time.Timer
	var drillC <-chan time.Time
	if r.config.RestoreDrillEnabled {
		drillTimer = time.NewTimer(r.nextRestoreDrillDelay())
		drillC = drillTimer.C
		defer drillTimer.Stop()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-backupTimer.C:
			if _, err := r.Backup(ctx); err != nil && ctx.Err() == nil {
				r.logger.ErrorContext(ctx, "PostgreSQL backup failed", "code", classifyMaintenanceError(err))
			}
			backupTimer.Reset(r.config.BackupInterval)
		case <-drillC:
			if _, err := r.RestoreDrill(ctx); err != nil && ctx.Err() == nil {
				r.logger.ErrorContext(ctx, "PostgreSQL restore drill failed", "code", classifyMaintenanceError(err))
			}
			drillTimer.Reset(r.config.RestoreDrillInterval)
		}
	}
}

func (r *Runner) Backup(ctx context.Context) (domain.MaintenanceRun, error) {
	started := r.now()
	run := domain.MaintenanceRun{ID: randomUUID(), Type: "backup", Status: "running", Result: map[string]any{}, StartedAt: started}
	if err := r.recorder.CreateMaintenanceRun(ctx, run); err != nil {
		return run, err
	}
	manifest, err := r.createBackup(ctx, started)
	finished := r.now()
	run.FinishedAt = &finished
	if err != nil {
		run.Status = "failed"
		run.ErrorCode = classifyMaintenanceError(err)
	} else {
		run.Status = "succeeded"
		run.ArtifactName = manifest.ArchiveFile
		run.ArtifactBytes = &manifest.SizeBytes
		run.ChecksumSHA256 = manifest.SHA256
		run.Result = map[string]any{
			"format": manifest.ArchiveFormat, "database": manifest.DatabaseName,
			"retentionDays": manifest.RetentionDays, "minimumBackups": manifest.MinimumBackups,
		}
	}
	if finalizeErr := r.completeRun(ctx, run); err == nil && finalizeErr != nil {
		err = finalizeErr
	}
	return run, err
}

func (r *Runner) createBackup(ctx context.Context, started time.Time) (backupManifest, error) {
	if err := os.MkdirAll(r.config.BackupDirectory, 0o700); err != nil {
		return backupManifest{}, fmt.Errorf("create backup directory: %w", err)
	}
	connection, password, databaseName, err := connectionDetails(r.config.DatabaseURL)
	if err != nil {
		return backupManifest{}, err
	}
	stem := "relayctl-" + started.UTC().Format("20060102T150405000Z")
	archiveName := stem + ".dump"
	manifestName := stem + ".manifest.json"
	if !archiveNamePattern.MatchString(archiveName) || !manifestNamePattern.MatchString(manifestName) {
		return backupManifest{}, errors.New("generated backup name failed validation")
	}
	stage, err := os.MkdirTemp(r.config.BackupDirectory, ".partial-")
	if err != nil {
		return backupManifest{}, fmt.Errorf("create backup staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	archiveStage := filepath.Join(stage, archiveName)
	manifestStage := filepath.Join(stage, manifestName)
	commandCtx, cancel := context.WithTimeout(ctx, r.config.CommandTimeout)
	err = runPostgresCommand(commandCtx, r.config.PGDumpPath, password,
		"--dbname="+connection, "--format=custom", "--compress=6", "--no-owner", "--no-privileges", "--file="+archiveStage)
	cancel()
	if err != nil {
		return backupManifest{}, fmt.Errorf("pg_dump backup: %w", err)
	}
	info, err := os.Stat(archiveStage)
	if err != nil || info.Size() == 0 {
		return backupManifest{}, errors.New("pg_dump did not create a non-empty archive")
	}
	verifyCtx, cancelVerify := context.WithTimeout(ctx, r.config.CommandTimeout)
	err = runPostgresCommand(verifyCtx, r.config.PGRestorePath, password, "--list", archiveStage)
	cancelVerify()
	if err != nil {
		return backupManifest{}, fmt.Errorf("verify backup archive: %w", err)
	}
	checksum, err := fileSHA256(archiveStage)
	if err != nil {
		return backupManifest{}, err
	}
	manifest := backupManifest{
		SchemaVersion: 1, Kind: "relayctl-postgresql-backup", CreatedAt: started.UTC(), CompletedAt: r.now(),
		ArchiveFile: archiveName, ArchiveFormat: "postgresql-custom", SizeBytes: info.Size(), SHA256: checksum,
		DatabaseName: databaseName, RestoreRole: r.config.RestoreRole, RetentionDays: r.config.BackupRetentionDays,
		MinimumBackups: r.config.MinimumBackups, Application: "relayctl",
	}
	if err := writeJSONFile(manifestStage, manifest, 0o600); err != nil {
		return backupManifest{}, err
	}
	archiveFinal := filepath.Join(r.config.BackupDirectory, archiveName)
	manifestFinal := filepath.Join(r.config.BackupDirectory, manifestName)
	if _, err := os.Stat(archiveFinal); err == nil {
		return backupManifest{}, errors.New("backup archive already exists")
	}
	if err := os.Rename(archiveStage, archiveFinal); err != nil {
		return backupManifest{}, fmt.Errorf("publish backup archive: %w", err)
	}
	if err := os.Rename(manifestStage, manifestFinal); err != nil {
		_ = os.Remove(archiveFinal)
		return backupManifest{}, fmt.Errorf("publish backup manifest: %w", err)
	}
	if err := r.applyBackupRetention(); err != nil {
		r.logger.Warn("backup published but retention cleanup failed", "code", classifyMaintenanceError(err))
	}
	return manifest, nil
}

func (r *Runner) RestoreDrill(ctx context.Context) (domain.MaintenanceRun, error) {
	started := r.now()
	run := domain.MaintenanceRun{ID: randomUUID(), Type: "restore_drill", Status: "running", Result: map[string]any{}, StartedAt: started}
	if err := r.recorder.CreateMaintenanceRun(ctx, run); err != nil {
		return run, err
	}
	report, reportName, err := r.runRestoreDrill(ctx, started)
	finished := r.now()
	run.FinishedAt = &finished
	if err != nil {
		run.Status = "failed"
		run.ErrorCode = classifyMaintenanceError(err)
	} else {
		run.Status = "succeeded"
		run.ArtifactName = reportName
		run.Result = map[string]any{
			"sourceArchive": report.SourceArchive, "sourceSha256": report.SourceSHA256,
			"migrationCount": report.MigrationCount, "latestMigration": report.LatestMigration,
			"publicTableCount": report.PublicTableCount, "isolatedDatabaseRemoved": report.IsolatedDatabaseRemoved,
		}
	}
	if finalizeErr := r.completeRun(ctx, run); err == nil && finalizeErr != nil {
		err = finalizeErr
	}
	return run, err
}

func (r *Runner) runRestoreDrill(ctx context.Context, started time.Time) (restoreDrillReport, string, error) {
	manifest, err := r.latestManifest()
	if err != nil {
		return restoreDrillReport{}, "", err
	}
	archivePath := filepath.Join(r.config.BackupDirectory, manifest.ArchiveFile)
	checksum, err := fileSHA256(archivePath)
	if err != nil || checksum != manifest.SHA256 {
		return restoreDrillReport{}, "", errors.New("backup checksum verification failed")
	}
	connection, password, _, err := connectionDetails(r.config.DatabaseURL)
	if err != nil {
		return restoreDrillReport{}, "", err
	}
	verifyConnection, verifyPassword, _, err := connectionDetails(r.config.VerifyDatabaseURL)
	if err != nil {
		return restoreDrillReport{}, "", err
	}
	adminConnection, err := databaseURLWithName(connection, "postgres")
	if err != nil {
		return restoreDrillReport{}, "", err
	}
	targetName := "relayctl_restore_drill_" + started.UTC().Format("20060102150405") + "_" + randomHex(3)
	targetConnection, err := databaseURLWithName(connection, targetName)
	if err != nil {
		return restoreDrillReport{}, "", err
	}
	verifyTargetConnection, err := databaseURLWithName(verifyConnection, targetName)
	if err != nil {
		return restoreDrillReport{}, "", err
	}
	report := restoreDrillReport{SchemaVersion: 1, Kind: "relayctl-postgresql-restore-drill", StartedAt: started.UTC(), SourceArchive: manifest.ArchiveFile, SourceSHA256: manifest.SHA256}
	created := false
	commandCtx, cancel := context.WithTimeout(ctx, r.config.CommandTimeout)
	err = runPostgresCommand(commandCtx, r.config.CreateDBPath, password, createDatabaseArguments(adminConnection, targetName, r.config.RestoreRole)...)
	cancel()
	if err != nil {
		return report, "", fmt.Errorf("create isolated restore database: %w", err)
	}
	created = true
	defer func() {
		if !created {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cleanupCancel()
		if runPostgresCommand(cleanupCtx, r.config.DropDBPath, password, "--maintenance-db="+adminConnection, "--if-exists", "--force", targetName) == nil {
			report.IsolatedDatabaseRemoved = true
		}
	}()
	restoreCtx, cancelRestore := context.WithTimeout(ctx, r.config.CommandTimeout)
	err = runPostgresCommand(restoreCtx, r.config.PGRestorePath, password, restoreDatabaseArguments(targetConnection, archivePath, r.config.RestoreRole)...)
	cancelRestore()
	if err != nil {
		return report, "", fmt.Errorf("restore isolated database: %w", err)
	}
	query := "SELECT count(*)::text || E'\\t' || COALESCE((SELECT count(*) FROM public.schema_migrations),0)::text || E'\\t' || COALESCE((SELECT max(version) FROM public.schema_migrations),0)::text FROM pg_catalog.pg_tables WHERE schemaname='public';"
	inspectCtx, cancelInspect := context.WithTimeout(ctx, 2*time.Minute)
	output, err := runPostgresCommandOutput(inspectCtx, r.config.PSQLPath, verifyPassword, "--no-psqlrc", "--tuples-only", "--no-align", "--set=ON_ERROR_STOP=1", "--dbname="+verifyTargetConnection, "--command", query)
	cancelInspect()
	if err != nil {
		return report, "", fmt.Errorf("inspect isolated database: %w", err)
	}
	parts := strings.Split(strings.TrimSpace(output), "\t")
	if len(parts) != 3 {
		return report, "", errors.New("restore drill inspection returned an invalid result")
	}
	report.PublicTableCount, _ = strconv.ParseInt(parts[0], 10, 64)
	report.MigrationCount, _ = strconv.ParseInt(parts[1], 10, 64)
	report.LatestMigration, _ = strconv.ParseInt(parts[2], 10, 64)
	if report.PublicTableCount < 2 || report.MigrationCount < 1 {
		return report, "", errors.New("restored database did not pass schema verification")
	}
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	err = runPostgresCommand(cleanupCtx, r.config.DropDBPath, password, "--maintenance-db="+adminConnection, "--if-exists", "--force", targetName)
	cleanupCancel()
	if err != nil {
		return report, "", fmt.Errorf("remove isolated restore database: %w", err)
	}
	created = false
	report.IsolatedDatabaseRemoved = true
	report.Succeeded = true
	report.CompletedAt = r.now()
	reportRoot := filepath.Join(r.config.BackupDirectory, "restore-drills")
	if err := os.MkdirAll(reportRoot, 0o700); err != nil {
		return report, "", err
	}
	reportName := "restore-drill-" + started.UTC().Format("20060102T150405000Z") + ".json"
	if err := writeJSONFile(filepath.Join(reportRoot, reportName), report, 0o600); err != nil {
		return report, "", err
	}
	_ = r.applyReportRetention(reportRoot)
	return report, reportName, nil
}

func (r *Runner) completeRun(ctx context.Context, run domain.MaintenanceRun) error {
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return r.recorder.CompleteMaintenanceRun(finalizeCtx, run)
}

func (r *Runner) latestManifest() (backupManifest, error) {
	entries, err := r.readManifests()
	if err != nil {
		return backupManifest{}, err
	}
	if len(entries) == 0 {
		return backupManifest{}, errors.New("no verified backup manifest is available")
	}
	return entries[0].manifest, nil
}

type manifestEntry struct {
	path     string
	manifest backupManifest
}

func (r *Runner) readManifests() ([]manifestEntry, error) {
	paths, err := filepath.Glob(filepath.Join(r.config.BackupDirectory, "relayctl-*.manifest.json"))
	if err != nil {
		return nil, err
	}
	result := make([]manifestEntry, 0, len(paths))
	for _, path := range paths {
		if !manifestNamePattern.MatchString(filepath.Base(path)) {
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		var manifest backupManifest
		decodeErr := json.NewDecoder(io.LimitReader(file, 64*1024)).Decode(&manifest)
		_ = file.Close()
		if decodeErr != nil || manifest.SchemaVersion != 1 || manifest.Kind != "relayctl-postgresql-backup" || !archiveNamePattern.MatchString(manifest.ArchiveFile) || len(manifest.SHA256) != 64 {
			continue
		}
		result = append(result, manifestEntry{path: path, manifest: manifest})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].manifest.CreatedAt.After(result[j].manifest.CreatedAt) })
	return result, nil
}

func (r *Runner) applyBackupRetention() error {
	entries, err := r.readManifests()
	if err != nil {
		return err
	}
	cutoff := r.now().AddDate(0, 0, -r.config.BackupRetentionDays)
	for index, entry := range entries {
		if index < r.config.MinimumBackups || !entry.manifest.CreatedAt.Before(cutoff) {
			continue
		}
		archivePath := filepath.Join(r.config.BackupDirectory, entry.manifest.ArchiveFile)
		if filepath.Dir(archivePath) != r.config.BackupDirectory {
			continue
		}
		if err := os.Remove(archivePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Remove(entry.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (r *Runner) applyReportRetention(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	cutoff := r.now().AddDate(0, 0, -r.config.RestoreReportDays)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "restore-drill-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(root, entry.Name()))
		}
	}
	return nil
}

func (r *Runner) nextBackupDelay() time.Duration {
	manifest, err := r.latestManifest()
	if err != nil {
		return initialRunDelay
	}
	due := manifest.CompletedAt.Add(r.config.BackupInterval).Sub(r.now())
	if due < initialRunDelay {
		return initialRunDelay
	}
	return due
}

func (r *Runner) nextRestoreDrillDelay() time.Duration {
	root := filepath.Join(r.config.BackupDirectory, "restore-drills")
	entries, _ := filepath.Glob(filepath.Join(root, "restore-drill-*.json"))
	var latest time.Time
	for _, path := range entries {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	if latest.IsZero() {
		return 5 * time.Minute
	}
	due := latest.Add(r.config.RestoreDrillInterval).Sub(r.now())
	if due < 5*time.Minute {
		return 5 * time.Minute
	}
	return due
}

func connectionDetails(value string) (connection, password, database string, err error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" || parsed.Host == "" {
		return "", "", "", errors.New("database URL must be a PostgreSQL connection URI")
	}
	if parsed.Fragment != "" {
		return "", "", "", errors.New("database URL must not contain a fragment")
	}
	database = strings.TrimPrefix(parsed.EscapedPath(), "/")
	if decoded, decodeErr := url.PathUnescape(database); decodeErr == nil {
		database = decoded
	}
	if database == "" || strings.ContainsAny(database, "\\/") {
		return "", "", "", errors.New("database URL must name one database")
	}
	if parsed.User != nil {
		password, _ = parsed.User.Password()
		parsed.User = url.User(parsed.User.Username())
	}
	return parsed.String(), password, database, nil
}

func databaseURLWithName(value, database string) (string, error) {
	if database == "" || strings.ContainsAny(database, "\\/") {
		return "", errors.New("database name is invalid")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", err
	}
	parsed.Path = "/" + database
	parsed.RawPath = ""
	return parsed.String(), nil
}

func createDatabaseArguments(maintenanceDatabase, targetDatabase, restoreRole string) []string {
	arguments := []string{"--maintenance-db=" + maintenanceDatabase}
	if restoreRole != "" {
		arguments = append(arguments, "--owner="+restoreRole)
	}
	return append(arguments, targetDatabase)
}

func restoreDatabaseArguments(targetDatabase, archivePath, restoreRole string) []string {
	arguments := []string{"--dbname=" + targetDatabase, "--no-owner", "--no-privileges"}
	if restoreRole != "" {
		arguments = append(arguments, "--role="+restoreRole)
	}
	return append(arguments, archivePath)
}

func runPostgresCommand(ctx context.Context, path, password string, args ...string) error {
	_, err := runPostgresCommandOutput(ctx, path, password, args...)
	return err
}

func runPostgresCommandOutput(ctx context.Context, path, password string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, path, args...)
	command.Env = append(os.Environ(), "PGPASSWORD="+password, "PGCONNECT_TIMEOUT=10")
	var output strings.Builder
	command.Stdout = &limitedWriter{writer: &output, remaining: 64 * 1024}
	command.Stderr = &limitedWriter{writer: io.Discard, remaining: 64 * 1024}
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s exited unsuccessfully", filepath.Base(path))
	}
	return output.String(), nil
}

type limitedWriter struct {
	writer    io.Writer
	remaining int64
}

func (w *limitedWriter) Write(payload []byte) (int, error) {
	original := len(payload)
	if w.remaining > 0 {
		portion := payload
		if int64(len(portion)) > w.remaining {
			portion = portion[:w.remaining]
		}
		_, _ = w.writer.Write(portion)
		w.remaining -= int64(len(portion))
	}
	return original, nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func writeJSONFile(path string, value any, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	encodeErr := encoder.Encode(value)
	closeErr := file.Close()
	if encodeErr != nil {
		_ = os.Remove(path)
		return encodeErr
	}
	return closeErr
}

func classifyMaintenanceError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "checksum"):
		return "checksum_failed"
	case strings.Contains(message, "pg_dump"):
		return "backup_command_failed"
	case strings.Contains(message, "pg_restore") || strings.Contains(message, "restore"):
		return "restore_failed"
	case strings.Contains(message, "permission") || strings.Contains(message, "access"):
		return "filesystem_denied"
	default:
		return "maintenance_failed"
	}
}

func executableOr(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

func randomUUID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return fmt.Sprintf("00000000-0000-4000-8000-%012x", time.Now().UnixNano()&0xffffffffffff)
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}

func randomHex(size int) string {
	bytes := make([]byte, size)
	_, _ = rand.Read(bytes)
	return hex.EncodeToString(bytes)
}
