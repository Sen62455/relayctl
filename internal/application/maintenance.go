package application

import (
	"context"
	"log/slog"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
)

const (
	securitySessionCleanupInterval = time.Hour
	retentionInitialDelay          = 2 * time.Minute
	retentionRunInterval           = 24 * time.Hour
	retentionRunTimeout            = 30 * time.Minute
)

// RunSecurityMaintenanceWorker removes expired sessions hourly and executes
// the configured rollup/retention policy daily. PostgreSQL advisory locking
// keeps the retention transaction single-writer across multiple replicas.
func (s *Service) RunSecurityMaintenanceWorker(ctx context.Context, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	workerCtx := identity.WithPrincipal(ctx, domain.Principal{Type: "system", Name: "maintenance-worker", DisplayName: "Maintenance worker"})
	cleanup := func() {
		cleanupCtx, cancel := context.WithTimeout(workerCtx, 30*time.Second)
		defer cancel()
		deleted, err := s.store.DeleteExpiredAuthSessions(cleanupCtx, s.now())
		if err != nil {
			if ctx.Err() == nil {
				logger.WarnContext(ctx, "expired session cleanup failed")
			}
			return
		}
		if deleted > 0 {
			logger.InfoContext(ctx, "expired sessions removed", "count", deleted)
		}
	}
	runRetention := func() {
		runCtx, cancel := context.WithTimeout(workerCtx, retentionRunTimeout)
		defer cancel()
		result, err := s.RunRetention(runCtx)
		if err != nil {
			if ctx.Err() == nil {
				logger.WarnContext(ctx, "scheduled retention failed")
			}
			return
		}
		logger.InfoContext(ctx, "scheduled retention completed",
			"skipped", result.Skipped,
			"rollupsWritten", result.RollupsWritten,
			"requestRowsPurged", result.RequestObservationsPurged,
		)
	}

	cleanup()
	cleanupTicker := time.NewTicker(securitySessionCleanupInterval)
	defer cleanupTicker.Stop()
	retentionTimer := time.NewTimer(retentionInitialDelay)
	defer retentionTimer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-cleanupTicker.C:
			cleanup()
		case <-retentionTimer.C:
			runRetention()
			retentionTimer.Reset(retentionRunInterval)
		}
	}
}
