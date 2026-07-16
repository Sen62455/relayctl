package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

type fakeQueue struct {
	mu         sync.Mutex
	jobs       []domain.HealthCheckJob
	claimError error
	claimCalls int
	maxLimit   int
	claimed    chan struct{}
}

func (q *fakeQueue) ClaimCollectionJobs(
	_ context.Context,
	_ string,
	limit int,
	_ time.Duration,
) ([]domain.HealthCheckJob, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.claimCalls++
	q.maxLimit = max(q.maxLimit, limit)
	if q.claimed != nil {
		select {
		case q.claimed <- struct{}{}:
		default:
		}
	}
	if q.claimError != nil {
		err := q.claimError
		q.claimError = nil
		return nil, err
	}
	count := min(limit, len(q.jobs))
	jobs := append([]domain.HealthCheckJob(nil), q.jobs[:count]...)
	q.jobs = q.jobs[count:]
	return jobs, nil
}

type runnerFunc func(context.Context, domain.HealthCheckJob, string) error

func (fn runnerFunc) RunCollectionJob(ctx context.Context, job domain.HealthCheckJob, worker string) error {
	return fn(ctx, job, worker)
}

type cancelAfterClaimQueue struct {
	jobs     []domain.HealthCheckJob
	claimed  chan struct{}
	released chan []domain.HealthCheckJob
}

func (q *cancelAfterClaimQueue) ClaimCollectionJobs(ctx context.Context, _ string, _ int, _ time.Duration) ([]domain.HealthCheckJob, error) {
	close(q.claimed)
	<-ctx.Done()
	return append([]domain.HealthCheckJob(nil), q.jobs...), nil
}

func (q *cancelAfterClaimQueue) ReleaseCollectionJobs(_ context.Context, jobs []domain.HealthCheckJob) error {
	q.released <- append([]domain.HealthCheckJob(nil), jobs...)
	return nil
}

func TestNewAppliesOperationalDefaults(t *testing.T) {
	scheduler, err := New(&fakeQueue{}, runnerFunc(func(context.Context, domain.HealthCheckJob, string) error {
		return nil
	}), Config{}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if scheduler.config.WorkerID == "" {
		t.Fatal("expected generated worker ID")
	}
	if scheduler.config.BatchSize != DefaultBatchSize || scheduler.config.Concurrency != DefaultConcurrency {
		t.Fatalf("unexpected work limits: %#v", scheduler.config)
	}
	if scheduler.config.LeaseDuration != 90*time.Second || scheduler.config.PollInterval != time.Second {
		t.Fatalf("unexpected timing defaults: %#v", scheduler.config)
	}
}

func TestRunBoundsConcurrencyAndContinuesUntilCancelled(t *testing.T) {
	jobs := make([]domain.HealthCheckJob, 12)
	for index := range jobs {
		jobs[index] = domain.HealthCheckJob{
			InstanceID:             string(rune('a' + index)),
			Stream:                 "health",
			ExpectedConfigRevision: 1,
		}
	}
	queue := &fakeQueue{jobs: jobs}

	var active atomic.Int32
	var maximum atomic.Int32
	var completed atomic.Int32
	allDone := make(chan struct{})
	var closeDone sync.Once
	runner := runnerFunc(func(context.Context, domain.HealthCheckJob, string) error {
		current := active.Add(1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		active.Add(-1)
		if completed.Add(1) == int32(len(jobs)) {
			closeDone.Do(func() { close(allDone) })
		}
		return nil
	})

	scheduler, err := New(queue, runner, Config{
		WorkerID:     "test-worker",
		BatchSize:    4,
		Concurrency:  4,
		PollInterval: 5 * time.Millisecond,
	}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- scheduler.Run(ctx) }()
	select {
	case <-allDone:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler did not process all claimed jobs")
	}
	cancel()
	if err := waitRun(t, runDone); err != nil {
		t.Fatal(err)
	}
	if got := maximum.Load(); got > 4 {
		t.Fatalf("concurrency exceeded limit: %d", got)
	}
	if queue.maxLimit > 4 {
		t.Fatalf("claim exceeded available capacity: %d", queue.maxLimit)
	}
}

func TestRunWaitsForInFlightCheckOnCancellation(t *testing.T) {
	queue := &fakeQueue{jobs: []domain.HealthCheckJob{{
		InstanceID:             "instance-1",
		Stream:                 "health",
		ExpectedConfigRevision: 3,
	}}}
	started := make(chan struct{})
	finished := make(chan struct{})
	runner := runnerFunc(func(ctx context.Context, _ domain.HealthCheckJob, _ string) error {
		close(started)
		<-ctx.Done()
		close(finished)
		return ctx.Err()
	})
	scheduler, err := New(queue, runner, Config{PollInterval: 5 * time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- scheduler.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("health check did not start")
	}
	cancel()
	if err := waitRun(t, runDone); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("Run returned before the in-flight check finished")
	}
}

func TestRunReleasesClaimedJobsThatWereNotStarted(t *testing.T) {
	jobs := []domain.HealthCheckJob{{InstanceID: "instance-claimed", Stream: "health", LeaseOwner: "lease-1"}}
	queue := &cancelAfterClaimQueue{jobs: jobs, claimed: make(chan struct{}), released: make(chan []domain.HealthCheckJob, 1)}
	runnerCalled := atomic.Bool{}
	scheduler, err := New(queue, runnerFunc(func(context.Context, domain.HealthCheckJob, string) error {
		runnerCalled.Store(true)
		return nil
	}), Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- scheduler.Run(ctx) }()
	<-queue.claimed
	cancel()
	if err := waitRun(t, runDone); err != nil {
		t.Fatal(err)
	}
	if runnerCalled.Load() {
		t.Fatal("scheduler started a job after cancellation")
	}
	select {
	case released := <-queue.released:
		if len(released) != 1 || released[0].LeaseOwner != "lease-1" {
			t.Fatalf("unexpected released jobs: %+v", released)
		}
	default:
		t.Fatal("scheduler did not release the unstarted claim")
	}
}

func TestRunLogsQueueAndRunnerErrorsThenKeepsPolling(t *testing.T) {
	queue := &fakeQueue{
		jobs: []domain.HealthCheckJob{{
			InstanceID:             "instance-2",
			Stream:                 "health",
			ExpectedConfigRevision: 7,
		}},
		claimError: errors.New("database unavailable"),
		claimed:    make(chan struct{}, 8),
	}
	var logOutput bytes.Buffer
	runnerCalled := make(chan struct{})
	runner := runnerFunc(func(context.Context, domain.HealthCheckJob, string) error {
		close(runnerCalled)
		return errors.New("probe failed")
	})
	scheduler, err := New(queue, runner, Config{
		WorkerID:     "error-worker",
		PollInterval: 5 * time.Millisecond,
	}, slog.New(slog.NewTextHandler(&logOutput, nil)))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- scheduler.Run(ctx) }()
	select {
	case <-runnerCalled:
	case <-time.After(time.Second):
		t.Fatal("scheduler stopped after a queue error")
	}
	cancel()
	if err := waitRun(t, runDone); err != nil {
		t.Fatal(err)
	}
	output := logOutput.String()
	if !strings.Contains(output, "claim collection jobs") || !strings.Contains(output, "run collection job") {
		t.Fatalf("expected queue and runner errors in logs, got %q", output)
	}
}

func waitRun(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
		return nil
	}
}
