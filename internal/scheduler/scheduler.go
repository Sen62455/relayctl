package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	DefaultBatchSize     = 4
	DefaultConcurrency   = 4
	DefaultLeaseDuration = 90 * time.Second
	DefaultPollInterval  = time.Second
)

var ErrAlreadyRunning = errors.New("scheduler is already running")

// Queue atomically leases due collection jobs to one scheduler worker.
type Queue interface {
	ClaimCollectionJobs(context.Context, string, int, time.Duration) ([]domain.CollectionJob, error)
}

type leaseReleaser interface {
	ReleaseCollectionJobs(context.Context, []domain.CollectionJob) error
}

// Runner performs and completes a claimed collection. Implementations own
// result persistence and must release or reschedule the queue lease.
type Runner interface {
	RunCollectionJob(context.Context, domain.CollectionJob, string) error
}

type Config struct {
	WorkerID      string
	BatchSize     int
	Concurrency   int
	LeaseDuration time.Duration
	PollInterval  time.Duration
}

type Scheduler struct {
	queue  Queue
	runner Runner
	logger *slog.Logger
	config Config

	runMu   sync.Mutex
	running bool
}

func New(queue Queue, runner Runner, config Config, logger *slog.Logger) (*Scheduler, error) {
	if queue == nil {
		return nil, errors.New("scheduler queue is required")
	}
	if runner == nil {
		return nil, errors.New("scheduler runner is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	config = normalizeConfig(config)
	return &Scheduler{
		queue:  queue,
		runner: runner,
		logger: logger,
		config: config,
	}, nil
}

// Run polls until ctx is cancelled, then waits for every in-flight check to
// observe cancellation and finish before returning.
func (s *Scheduler) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("scheduler context is required")
	}
	if !s.beginRun() {
		return ErrAlreadyRunning
	}
	defer s.endRun()

	s.logger.InfoContext(ctx, "collection scheduler started",
		"worker", s.config.WorkerID,
		"batchSize", s.config.BatchSize,
		"concurrency", s.config.Concurrency,
		"lease", s.config.LeaseDuration,
	)

	slots := make(chan struct{}, s.config.Concurrency)
	wake := make(chan struct{}, 1)
	var workers sync.WaitGroup

	for ctx.Err() == nil {
		available := cap(slots) - len(slots)
		if available == 0 {
			if !waitForWake(ctx, wake, 0) {
				break
			}
			continue
		}

		limit := min(s.config.BatchSize, available)
		jobs, err := s.queue.ClaimCollectionJobs(
			ctx,
			s.config.WorkerID,
			limit,
			s.config.LeaseDuration,
		)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			s.logger.ErrorContext(ctx, "claim collection jobs", "error", err)
			if !waitForWake(ctx, wake, s.config.PollInterval) {
				break
			}
			continue
		}

	dispatch:
		for index, job := range jobs {
			if ctx.Err() != nil {
				s.releaseClaims(jobs[index:])
				break dispatch
			}
			select {
			case slots <- struct{}{}:
				workers.Add(1)
				go s.runJob(ctx, job, slots, wake, &workers)
			case <-ctx.Done():
				s.releaseClaims(jobs[index:])
				break dispatch
			}
		}

		if len(jobs) == 0 && !waitForWake(ctx, wake, s.config.PollInterval) {
			break
		}
	}

	workers.Wait()
	s.logger.Info("collection scheduler stopped", "worker", s.config.WorkerID)
	return nil
}

func (s *Scheduler) releaseClaims(jobs []domain.CollectionJob) {
	releaser, ok := s.queue.(leaseReleaser)
	if !ok || len(jobs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := releaser.ReleaseCollectionJobs(ctx, jobs); err != nil {
		s.logger.Error("release unstarted collection jobs", "count", len(jobs), "error", err)
	}
}

func (s *Scheduler) runJob(
	ctx context.Context,
	job domain.CollectionJob,
	slots chan struct{},
	wake chan<- struct{},
	workers *sync.WaitGroup,
) {
	defer func() {
		<-slots
		workers.Done()
		select {
		case wake <- struct{}{}:
		default:
		}
	}()

	if err := s.runner.RunCollectionJob(ctx, job, s.config.WorkerID); err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return
		}
		s.logger.ErrorContext(ctx, "run collection job",
			"instanceId", job.InstanceID,
			"stream", job.Stream,
			"configRevision", job.ExpectedConfigRevision,
			"error", err,
		)
	}
}

func (s *Scheduler) beginRun() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *Scheduler) endRun() {
	s.runMu.Lock()
	s.running = false
	s.runMu.Unlock()
}

func normalizeConfig(config Config) Config {
	config.WorkerID = strings.TrimSpace(config.WorkerID)
	if config.WorkerID == "" {
		config.WorkerID = defaultWorkerID()
	}
	if config.BatchSize <= 0 {
		config.BatchSize = DefaultBatchSize
	}
	if config.Concurrency <= 0 {
		config.Concurrency = DefaultConcurrency
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = DefaultLeaseDuration
	}
	if config.PollInterval <= 0 {
		config.PollInterval = DefaultPollInterval
	}
	return config
}

func defaultWorkerID() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "localhost"
	}
	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		return fmt.Sprintf("relayctl-%s-%d", hostname, os.Getpid())
	}
	return fmt.Sprintf("relayctl-%s-%d-%s", hostname, os.Getpid(), hex.EncodeToString(random))
}

// A zero delay waits only for a completed worker or cancellation.
func waitForWake(ctx context.Context, wake <-chan struct{}, delay time.Duration) bool {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return false
		case <-wake:
			return true
		}
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-timer.C:
		return true
	}
}
