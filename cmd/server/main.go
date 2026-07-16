package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/database"
	"github.com/Sen62455/relayctl/internal/httpapi"
	"github.com/Sen62455/relayctl/internal/maintenance"
	"github.com/Sen62455/relayctl/internal/observability"
	"github.com/Sen62455/relayctl/internal/scheduler"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

var (
	version   = "dev"
	revision  = "unknown"
	buildTime = "unknown"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	storeMode := strings.ToLower(envString("APIM_STORE", "postgres"))
	if storeMode != "postgres" && storeMode != "memory" {
		logger.Error("invalid APIM_STORE", "value", storeMode, "allowed", "postgres,memory")
		os.Exit(1)
	}
	address := envString("APIM_ADDRESS", "127.0.0.1:8080")
	allowRemote := envBool(logger, "APIM_ALLOW_REMOTE", false)
	if err := validateListenAddress(address, allowRemote); err != nil {
		logger.Error("invalid APIM_ADDRESS", "error", err)
		os.Exit(1)
	}
	sessionSecure := envBool(logger, "APIM_SESSION_SECURE", false)
	if err := validateRemoteSessionSecurity(allowRemote, sessionSecure); err != nil {
		logger.Error("invalid remote session configuration", "error", err)
		os.Exit(1)
	}
	observer, err := observability.New(ctx, observability.Config{
		ServiceName:       envString("APIM_SERVICE_NAME", "relayctl"),
		Environment:       envString("APIM_ENVIRONMENT", "production"),
		OTLPTraceEndpoint: strings.TrimSpace(os.Getenv("APIM_OTEL_EXPORTER_OTLP_ENDPOINT")),
		OTLPTraceHeaders:  envStringMap(logger, "APIM_OTEL_EXPORTER_OTLP_HEADERS"),
		OTLPTraceInsecure: envBool(logger, "APIM_OTEL_EXPORTER_OTLP_INSECURE", false),
		TraceSampleRatio:  envFloat(logger, "APIM_OTEL_TRACE_SAMPLE_RATIO", 0.1, 0, 1),
	}, observability.BuildInfo{Version: version, Revision: revision, BuildTime: buildTime})
	if err != nil {
		logger.Error("configure observability", "error", err)
		os.Exit(1)
	}
	box, ephemeral := loadSecretBox(logger, storeMode == "memory")
	demoMode := envBool(logger, "APIM_DEMO_DATA", storeMode == "memory")
	databaseURL := envString("APIM_DATABASE_URL", "postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable")

	var (
		dataStore  store.Store
		readyCheck func(context.Context) error
		closeStore func()
	)
	switch storeMode {
	case "memory":
		dataStore = store.NewMemory()
		readyCheck = dataStore.Ping
		closeStore = func() {}
	case "postgres":
		openCtx, cancelOpen := context.WithTimeout(ctx, 10*time.Second)
		db, err := database.Open(openCtx, databaseURL)
		cancelOpen()
		if err == nil {
			err = db.Migrate(ctx)
		}
		if err == nil {
			keyCtx, cancelKey := context.WithTimeout(ctx, 10*time.Second)
			err = database.EnsureMasterKey(keyCtx, db.Pool(), box)
			cancelKey()
		}
		if err != nil {
			logger.Error("initialize PostgreSQL", "error", err)
			os.Exit(1)
		}
		dataStore = store.NewPostgres(db.Pool())
		readyCheck = func(ctx context.Context) error {
			if err := db.Ready(ctx); err != nil {
				return err
			}
			return database.CheckMasterKey(ctx, db.Pool(), box)
		}
		closeStore = db.Close
	}
	defer closeStore()
	readyCheck = observer.WrapReadiness(readyCheck)
	readyCtx, cancelReady := context.WithTimeout(ctx, 5*time.Second)
	if err := readyCheck(readyCtx); err != nil {
		cancelReady()
		logger.Error("initial readiness check", "error", err)
		os.Exit(1)
	}
	cancelReady()

	service := application.NewService(dataStore, box, connectors.DefaultRegistry(), demoMode)
	if err := service.ConfigureSessions(
		envDuration(logger, "APIM_SESSION_TTL", 7*24*time.Hour, time.Hour, 90*24*time.Hour),
		envDuration(logger, "APIM_SESSION_IDLE_TTL", 12*time.Hour, 15*time.Minute, 90*24*time.Hour),
	); err != nil {
		logger.Error("configure sessions", "error", err)
		os.Exit(1)
	}
	if err := service.ConfigureUpgrade(application.UpgradeConfig{
		Enabled: envBool(logger, "APIM_UPGRADE_CHECK_ENABLED", true), CurrentVersion: version,
		Repository: envString("APIM_RELEASE_REPOSITORY", "Sen62455/relayctl"),
	}); err != nil {
		logger.Error("configure upgrade checks", "error", err)
		os.Exit(1)
	}
	bootstrapUsername := strings.TrimSpace(os.Getenv("APIM_BOOTSTRAP_ADMIN_USERNAME"))
	bootstrapPassword := os.Getenv("APIM_BOOTSTRAP_ADMIN_PASSWORD")
	if err := service.EnsureBootstrapOwner(ctx, bootstrapUsername, bootstrapPassword); err != nil {
		logger.Error("initialize bootstrap owner", "error", err)
		os.Exit(1)
	}
	_ = os.Unsetenv("APIM_BOOTSTRAP_ADMIN_PASSWORD")
	if demoMode {
		if err := service.SeedDemo(ctx); err != nil {
			logger.Error("seed demo data", "error", err)
			os.Exit(1)
		}
	}

	maintenanceEnabled := envBool(logger, "APIM_MAINTENANCE_ENABLED", storeMode == "postgres")
	var maintenanceDone chan error
	if maintenanceEnabled {
		maintenanceDone = make(chan error, 1)
		go func() {
			err := service.RunSecurityMaintenanceWorker(ctx, logger)
			maintenanceDone <- err
			if err != nil {
				stop()
			}
		}()
	}

	upgradeWorkerDone := make(chan error, 1)
	go func() {
		err := service.RunUpgradeWorker(ctx, logger)
		upgradeWorkerDone <- err
		if err != nil {
			stop()
		}
	}()

	backupEnabled := envBool(logger, "APIM_BACKUP_ENABLED", false)
	var backupDone chan error
	if backupEnabled {
		if storeMode != "postgres" {
			logger.Error("APIM_BACKUP_ENABLED requires APIM_STORE=postgres")
			os.Exit(1)
		}
		backupDatabaseURL, verifyDatabaseURL, restoreRole := backupDatabaseSettings(databaseURL)
		backupRunner, err := maintenance.New(dataStore, maintenance.Config{
			DatabaseURL: backupDatabaseURL, VerifyDatabaseURL: verifyDatabaseURL, RestoreRole: restoreRole,
			BackupDirectory: envString("APIM_BACKUP_DIR", "./backups"),
			PGDumpPath:      strings.TrimSpace(os.Getenv("APIM_PG_DUMP_PATH")), PGRestorePath: strings.TrimSpace(os.Getenv("APIM_PG_RESTORE_PATH")),
			PSQLPath: strings.TrimSpace(os.Getenv("APIM_PSQL_PATH")), CreateDBPath: strings.TrimSpace(os.Getenv("APIM_CREATEDB_PATH")), DropDBPath: strings.TrimSpace(os.Getenv("APIM_DROPDB_PATH")),
			BackupInterval:       envDuration(logger, "APIM_BACKUP_INTERVAL", 24*time.Hour, time.Hour, 30*24*time.Hour),
			RestoreDrillInterval: envDuration(logger, "APIM_RESTORE_DRILL_INTERVAL", 7*24*time.Hour, 24*time.Hour, 90*24*time.Hour),
			BackupRetentionDays:  envInt(logger, "APIM_BACKUP_RETENTION_DAYS", 30, 1, 3650),
			RestoreReportDays:    envInt(logger, "APIM_RESTORE_REPORT_RETENTION_DAYS", 90, 1, 3650),
			MinimumBackups:       envInt(logger, "APIM_BACKUP_MINIMUM_COUNT", 7, 1, 1000),
			RestoreDrillEnabled:  envBool(logger, "APIM_RESTORE_DRILL_ENABLED", true),
		}, logger)
		if err != nil {
			logger.Error("configure PostgreSQL backup", "error", err)
			os.Exit(1)
		}
		backupDone = make(chan error, 1)
		go func() {
			err := backupRunner.Run(ctx)
			backupDone <- err
			if err != nil {
				stop()
			}
		}()
	}

	schedulerEnabled := envBool(logger, "APIM_SCHEDULER_ENABLED", storeMode == "postgres" && !demoMode)
	var schedulerDone chan error
	if schedulerEnabled {
		healthScheduler, err := scheduler.New(dataStore, service, scheduler.Config{
			WorkerID: strings.TrimSpace(os.Getenv("APIM_WORKER_ID")),
		}, logger)
		if err != nil {
			logger.Error("configure health scheduler", "error", err)
			os.Exit(1)
		}
		schedulerDone = make(chan error, 1)
		go func() {
			err := healthScheduler.Run(ctx)
			schedulerDone <- err
			if err != nil {
				stop()
			}
		}()
	}

	alertWorkerEnabled := envBool(logger, "APIM_ALERTS_ENABLED", true)
	var alertWorkerDone chan error
	if alertWorkerEnabled {
		alertWorkerDone = make(chan error, 1)
		go func() {
			err := service.RunAlertWorker(ctx, logger)
			alertWorkerDone <- err
			if err != nil {
				stop()
			}
		}()
	}

	managementWorkerEnabled := envBool(logger, "APIM_MANAGEMENT_WORKER_ENABLED", true)
	var managementWorkerDone chan error
	if managementWorkerEnabled {
		managementWorkerDone = make(chan error, 1)
		go func() {
			err := service.RunManagementWorker(ctx, logger)
			managementWorkerDone <- err
			if err != nil {
				stop()
			}
		}()
	}

	governanceWorkerEnabled := envBool(logger, "APIM_GOVERNANCE_WORKER_ENABLED", true)
	var governanceWorkerDone chan error
	if governanceWorkerEnabled {
		governanceWorkerDone = make(chan error, 1)
		go func() {
			err := service.RunGovernanceWorker(ctx, logger)
			governanceWorkerDone <- err
			if err != nil {
				stop()
			}
		}()
	}

	origins := strings.Split(envString("APIM_ALLOWED_ORIGINS", "http://localhost:5173,http://127.0.0.1:5173"), ",")
	operatorToken := strings.TrimSpace(os.Getenv("APIM_OPERATOR_TOKEN"))
	trustedProxyCIDRs, err := httpapi.ParseTrustedProxyCIDRs(os.Getenv("APIM_TRUSTED_PROXY_CIDRS"))
	if err != nil {
		logger.Error("invalid trusted proxy configuration", "name", "APIM_TRUSTED_PROXY_CIDRS", "error", err)
		os.Exit(1)
	}
	apiHandler := httpapi.NewHandlerWithOptions(service, origins, operatorToken, logger, httpapi.ServerOptions{
		SessionSecure:         sessionSecure,
		AllowRemote:           allowRemote,
		TrustedProxyCIDRs:     trustedProxyCIDRs,
		AuthRejectionRecorder: observer.RecordAuthRejection,
	}, readyCheck)
	rootHandler := apiHandler
	metricsEnabled := envBool(logger, "APIM_METRICS_ENABLED", true)
	metricsAllowRemote := envBool(logger, "APIM_METRICS_ALLOW_REMOTE", false)
	if metricsEnabled {
		rootMux := http.NewServeMux()
		rootMux.Handle("GET /metrics", metricsAccessHandler(observer.Handler(), metricsAllowRemote))
		rootMux.Handle("/", apiHandler)
		rootHandler = rootMux
	}
	httpServer := &http.Server{
		Addr:              address,
		Handler:           observer.Middleware(rootHandler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	logger.Info("RelayCtl API starting", "address", "http://"+address, "store", dataStore.Name(), "demo", demoMode, "scheduler", schedulerEnabled, "alerts", alertWorkerEnabled, "managementWorker", managementWorkerEnabled, "governanceWorker", governanceWorkerEnabled, "maintenance", maintenanceEnabled, "backup", backupEnabled, "metrics", metricsEnabled, "metricsRemote", metricsAllowRemote, "tracing", observer.TracingEnabled(), "ephemeralMasterKey", ephemeral)
	serverErr := make(chan error, 1)
	go func() {
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			serverErr <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-serverErr:
		logger.Error("serve HTTP", "error", err)
		stop()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown", "error", err)
	}
	if schedulerDone != nil {
		select {
		case err := <-schedulerDone:
			if err != nil {
				logger.Error("health scheduler stopped unexpectedly", "error", err)
			}
		case <-time.After(10 * time.Second):
			logger.Error("health scheduler shutdown timed out")
		}
	}
	if alertWorkerDone != nil {
		select {
		case err := <-alertWorkerDone:
			if err != nil {
				logger.Error("alert worker stopped unexpectedly", "error", err)
			}
		case <-time.After(10 * time.Second):
			logger.Error("alert worker shutdown timed out")
		}
	}
	if managementWorkerDone != nil {
		select {
		case err := <-managementWorkerDone:
			if err != nil {
				logger.Error("management worker stopped unexpectedly", "error", err)
			}
		case <-time.After(10 * time.Second):
			logger.Error("management worker shutdown timed out")
		}
	}
	if governanceWorkerDone != nil {
		select {
		case err := <-governanceWorkerDone:
			if err != nil {
				logger.Error("governance worker stopped unexpectedly", "error", err)
			}
		case <-time.After(10 * time.Second):
			logger.Error("governance worker shutdown timed out")
		}
	}
	if maintenanceDone != nil {
		waitWorker(logger, "security maintenance worker", maintenanceDone)
	}
	waitWorker(logger, "upgrade worker", upgradeWorkerDone)
	if backupDone != nil {
		waitWorker(logger, "backup worker", backupDone)
	}
	telemetryCtx, cancelTelemetry := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelTelemetry()
	if err := observer.Shutdown(telemetryCtx); err != nil {
		logger.Error("flush telemetry", "error", err)
	}
}

func loadSecretBox(logger *slog.Logger, allowEphemeral bool) (*secretbox.Box, bool) {
	value := strings.TrimSpace(os.Getenv("APIM_MASTER_KEY"))
	if value != "" {
		box, err := secretbox.FromBase64(value, 1)
		if err != nil {
			logger.Error("invalid APIM_MASTER_KEY", "error", err)
			os.Exit(1)
		}
		return box, false
	}
	if !allowEphemeral {
		logger.Error("APIM_MASTER_KEY is required when APIM_STORE=postgres")
		os.Exit(1)
	}
	box, _, err := secretbox.Random(1)
	if err != nil {
		logger.Error("generate ephemeral master key", "error", err)
		os.Exit(1)
	}
	logger.Warn("APIM_MASTER_KEY is not set; using an ephemeral key suitable only for memory development mode")
	return box, true
}

func envString(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func backupDatabaseSettings(databaseURL string) (backupDatabaseURL, verifyDatabaseURL, restoreRole string) {
	backupDatabaseURL = envString("APIM_BACKUP_DATABASE_URL", databaseURL)
	verifyDatabaseURL = envString("APIM_BACKUP_VERIFY_DATABASE_URL", databaseURL)
	restoreRole = strings.TrimSpace(os.Getenv("APIM_BACKUP_RESTORE_ROLE"))
	return backupDatabaseURL, verifyDatabaseURL, restoreRole
}

func envBool(logger *slog.Logger, key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		logger.Error("invalid boolean environment variable", "name", key, "value", value)
		os.Exit(1)
	}
	return parsed
}

func envDuration(logger *slog.Logger, key string, fallback, minimum, maximum time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed < minimum || parsed > maximum {
		logger.Error("invalid duration environment variable", "name", key)
		os.Exit(1)
	}
	return parsed
}

func envInt(logger *slog.Logger, key string, fallback, minimum, maximum int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		logger.Error("invalid integer environment variable", "name", key)
		os.Exit(1)
	}
	return parsed
}

func envFloat(logger *slog.Logger, key string, fallback, minimum, maximum float64) float64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed < minimum || parsed > maximum {
		logger.Error("invalid numeric environment variable", "name", key)
		os.Exit(1)
	}
	return parsed
}

func envStringMap(logger *slog.Logger, key string) map[string]string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return nil
	}
	result := map[string]string{}
	if err := json.Unmarshal([]byte(value), &result); err != nil || len(result) > 32 {
		logger.Error("invalid JSON object environment variable", "name", key)
		os.Exit(1)
	}
	for header, headerValue := range result {
		if strings.TrimSpace(header) == "" || len(header) > 100 || len(headerValue) > 4096 || strings.ContainsAny(header, "\r\n") || strings.ContainsAny(headerValue, "\r\n") {
			logger.Error("invalid telemetry header environment variable", "name", key)
			os.Exit(1)
		}
	}
	return result
}

func waitWorker(logger *slog.Logger, name string, done <-chan error) {
	select {
	case err := <-done:
		if err != nil {
			logger.Error(name+" stopped unexpectedly", "error", err)
		}
	case <-time.After(10 * time.Second):
		logger.Error(name + " shutdown timed out")
	}
}

func validateListenAddress(address string, allowRemote bool) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("parse listen address: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	if allowRemote && strings.TrimSpace(host) != "" {
		return nil
	}
	return fmt.Errorf("RelayCtl requires APIM_ALLOW_REMOTE=true for a non-loopback APIM_ADDRESS")
}

func validateRemoteSessionSecurity(allowRemote, sessionSecure bool) error {
	if allowRemote && !sessionSecure {
		return fmt.Errorf("APIM_ALLOW_REMOTE=true requires APIM_SESSION_SECURE=true")
	}
	return nil
}

func metricsAccessHandler(next http.Handler, allowRemote bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowRemote && !isLoopbackRemoteAddress(r.RemoteAddr) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "metrics endpoint is restricted to loopback clients", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackRemoteAddress(remoteAddress string) bool {
	remoteAddress = strings.TrimSpace(remoteAddress)
	if remoteAddress == "" {
		return false
	}
	host := remoteAddress
	if parsedHost, _, err := net.SplitHostPort(remoteAddress); err == nil {
		host = parsedHost
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
