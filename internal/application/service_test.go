package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type healthyConnector struct{}

func TestDashboardOverviewKeepsEmptyCollectionsAsArrays(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, true)
	overview, err := service.DashboardOverview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if overview.Incidents == nil || overview.RiskResources == nil || overview.TopologyRelations == nil {
		t.Fatalf("dashboard returned nil collections: %+v", overview)
	}
	payload, err := json.Marshal(overview)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"incidents":[]`, `"riskResources":[]`, `"topologyRelations":[]`} {
		if !bytes.Contains(payload, []byte(expected)) {
			t.Fatalf("dashboard JSON does not contain %s: %s", expected, payload)
		}
	}
}

func (healthyConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }
func (healthyConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy, Message: "ok", Capabilities: []string{"health"}}, nil
}

type credentialErrorStore struct {
	store.Store
	err error
}

func (s credentialErrorStore) GetCredential(context.Context, string) (domain.EncryptedCredential, error) {
	return domain.EncryptedCredential{}, s.err
}

type collectionConnector struct {
	kind       domain.PlatformKind
	probeCalls *int
}

func (c collectionConnector) Kind() domain.PlatformKind { return c.kind }

func (c collectionConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	*c.probeCalls++
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (c collectionConnector) CollectResources(context.Context, connectors.Target, connectors.Credential, string) (domain.ResourceCollection, error) {
	return domain.ResourceCollection{Kind: "account", CollectedAt: time.Now().UTC()}, nil
}

type probeOnlyConnector struct {
	kind       domain.PlatformKind
	probeCalls *int
}

func (c probeOnlyConnector) Kind() domain.PlatformKind { return c.kind }

func (c probeOnlyConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	*c.probeCalls++
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

type completionStore struct {
	store.Store
	completion domain.DataCollectionCompletion
}

func (s *completionStore) CompleteDataCollection(_ context.Context, completion domain.DataCollectionCompletion) error {
	s.completion = completion
	return nil
}

type managementCompletionStore struct {
	store.Store
	errors      []error
	calls       int
	completions []domain.ManagementOperationCompletion
}

func (s *managementCompletionStore) CompleteManagementOperation(_ context.Context, completion domain.ManagementOperationCompletion) error {
	s.calls++
	s.completions = append(s.completions, completion)
	if s.calls <= len(s.errors) {
		return s.errors[s.calls-1]
	}
	return nil
}

type usageReportStore struct {
	store.Store
	buckets []domain.UsageBucket
	report  *domain.UsageReport
}

func (s usageReportStore) ListUsageBuckets(context.Context, domain.UsageFilter) ([]domain.UsageBucket, error) {
	return s.buckets, nil
}

func (s usageReportStore) AggregateUsage(_ context.Context, filter domain.UsageFilter) (domain.UsageReport, error) {
	if s.report != nil {
		return *s.report, nil
	}
	summaries := map[domain.MeasurementLayer]*domain.UsageLayerSummary{
		domain.MeasurementEdge:     {Layer: domain.MeasurementEdge, Currency: "USD"},
		domain.MeasurementUpstream: {Layer: domain.MeasurementUpstream, Currency: "USD"},
	}
	points := map[time.Time]*domain.UsagePoint{}
	for _, bucket := range s.buckets {
		summary := summaries[bucket.MeasurementLayer]
		if summary == nil {
			continue
		}
		summary.Requests += bucket.Requests
		summary.Attempts += bucket.Attempts
		summary.Successes += bucket.Successes
		summary.Errors += bucket.Errors
		summary.InputTokens += bucket.InputTokens
		day := time.Date(bucket.BucketStart.Year(), bucket.BucketStart.Month(), bucket.BucketStart.Day(), 0, 0, 0, 0, time.UTC)
		point := points[day]
		if point == nil {
			point = &domain.UsagePoint{Timestamp: day}
			points[day] = point
		}
		point.UpstreamAttempts += bucket.Attempts
		point.EdgeRequests += bucket.Requests
		point.Errors += bucket.Errors
	}
	timestamps := make([]time.Time, 0, len(points))
	for timestamp := range points {
		timestamps = append(timestamps, timestamp)
	}
	sort.Slice(timestamps, func(i, j int) bool { return timestamps[i].Before(timestamps[j]) })
	series := make([]domain.UsagePoint, 0, len(timestamps))
	for _, timestamp := range timestamps {
		series = append(series, *points[timestamp])
	}
	return domain.UsageReport{
		From:              filter.From,
		To:                filter.To,
		PreviousFrom:      filter.PreviousFrom,
		PreviousTo:        filter.PreviousTo,
		Summaries:         []domain.UsageLayerSummary{*summaries[domain.MeasurementEdge], *summaries[domain.MeasurementUpstream]},
		PreviousSummaries: []domain.UsageLayerSummary{{Layer: domain.MeasurementEdge, Currency: "USD"}, {Layer: domain.MeasurementUpstream, Currency: "USD"}},
		Points:            series,
		Sources:           []domain.UsageSourceSummary{},
	}, nil
}

type blockingConnector struct {
	started chan struct{}
	release chan struct{}
}

type managementConnector struct {
	actionCalls         int
	response            connectors.ResourceActionResponse
	err                 error
	waitForCancellation bool
	started             chan struct{}
}

func (c *managementConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (c *managementConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (c *managementConnector) ResourceActions(_ connectors.ResourceActionContext, resource domain.ExternalResource) []domain.ResourceAction {
	if resource.Kind != "channel" {
		return []domain.ResourceAction{}
	}
	return []domain.ResourceAction{{
		ID: "enable", Label: "启用渠道", Confirmation: "确认启用", Tone: "default",
	}}
}

func (c *managementConnector) ExecuteResourceAction(
	ctx context.Context,
	_ connectors.Target,
	credential connectors.Credential,
	_ connectors.ResourceActionContext,
	resource domain.ExternalResource,
	action string,
) (connectors.ResourceActionResponse, error) {
	c.actionCalls++
	if credential["access_token"] != "action-secret" || resource.ExternalID != "42" || action != "enable" {
		return connectors.ResourceActionResponse{}, errors.New("unexpected management action input")
	}
	if c.waitForCancellation {
		close(c.started)
		<-ctx.Done()
		return connectors.ResourceActionResponse{}, ctx.Err()
	}
	return c.response, c.err
}

func (blockingConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }
func (c blockingConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	close(c.started)
	<-c.release
	return domain.ProbeResult{
		Status:       domain.HealthHealthy,
		Message:      "ok",
		Capabilities: []string{"health"},
		CheckedAt:    time.Now().UTC(),
	}, nil
}

func TestServiceDoesNotExposeCredential(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{0x31}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(store.NewMemory(), box, connectors.NewRegistry(healthyConnector{}), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "Edge",
		BaseURL:    "https://newapi.example.com",
		Credential: connectors.Credential{"access_token": "never-return-this", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !instance.CredentialConfigured {
		t.Fatal("expected credentialConfigured")
	}
	serialized := strings.ToLower(strings.Join([]string{instance.Name, instance.BaseURL, instance.LastError}, "|"))
	if strings.Contains(serialized, "never-return-this") {
		t.Fatal("instance exposed credential")
	}
	probe, err := service.ProbeInstance(context.Background(), instance.ID)
	if err != nil || probe.Status != domain.HealthHealthy {
		t.Fatalf("unexpected probe: %#v, %v", probe, err)
	}
}

func TestExecuteResourceActionAuditsAndSchedulesRefresh(t *testing.T) {
	changed := true
	connector := &managementConnector{response: connectors.ResourceActionResponse{
		HTTPStatus: 200,
		Result:     domain.ManagementActionResult{Changed: &changed},
	}}
	service, dataStore, resource := createManagementTestResource(t, connector)
	execution, err := service.ExecuteResourceAction(context.Background(), resource.ID, "enable")
	if err != nil {
		t.Fatal(err)
	}
	if connector.actionCalls != 1 || execution.Operation.Status != "succeeded" || execution.Operation.Result.Changed == nil || !*execution.Operation.Result.Changed {
		t.Fatalf("unexpected execution: %+v calls=%d", execution, connector.actionCalls)
	}
	if !execution.RefreshScheduled || execution.ScheduledAt == nil {
		t.Fatalf("resource refresh was not scheduled: %+v", execution)
	}
	operations, err := dataStore.ListManagementOperations(context.Background(), resource.ID, 10)
	if err != nil || len(operations) != 1 || operations[0].Status != "succeeded" || operations[0].Actor != "local-operator" {
		t.Fatalf("unexpected audit operations: %+v err=%v", operations, err)
	}
	detail, err := service.GetResourceDetail(context.Background(), resource.ID)
	if err != nil || len(detail.Actions) != 1 || len(detail.Operations) != 1 {
		t.Fatalf("detail did not expose action metadata and audit: %+v err=%v", detail, err)
	}
}

func TestExecuteResourceActionSanitizesUpstreamFailure(t *testing.T) {
	connector := &managementConnector{err: &connectors.RemoteError{
		StatusCode: 404,
		Message:    "secret-must-not-be-returned",
	}}
	service, dataStore, resource := createManagementTestResource(t, connector)
	_, err := service.ExecuteResourceAction(context.Background(), resource.ID, "enable")
	var actionErr *ManagementActionError
	if !errors.As(err, &actionErr) || actionErr.Code != "upstream_action_not_supported" || strings.Contains(err.Error(), "secret-must-not-be-returned") {
		t.Fatalf("unexpected sanitized action error: %#v", err)
	}
	operations, listErr := dataStore.ListManagementOperations(context.Background(), resource.ID, 10)
	if listErr != nil || len(operations) != 1 || operations[0].Status != "failed" || operations[0].ErrorCode != "upstream_action_not_supported" || operations[0].HTTPStatus == nil || *operations[0].HTTPStatus != 404 {
		t.Fatalf("unexpected failed audit: %+v err=%v", operations, listErr)
	}
	serialized, _ := json.Marshal(operations)
	if bytes.Contains(serialized, []byte("secret-must-not-be-returned")) {
		t.Fatalf("audit leaked upstream response: %s", serialized)
	}
}

func TestExecuteResourceActionRejectsUnlistedActionBeforeUpstream(t *testing.T) {
	connector := &managementConnector{}
	service, dataStore, resource := createManagementTestResource(t, connector)
	_, err := service.ExecuteResourceAction(context.Background(), resource.ID, "delete")
	if err == nil || connector.actionCalls != 0 {
		t.Fatalf("unlisted action was executed: calls=%d err=%v", connector.actionCalls, err)
	}
	operations, listErr := dataStore.ListManagementOperations(context.Background(), resource.ID, 10)
	if listErr != nil || len(operations) != 0 {
		t.Fatalf("rejected action created audit record: %+v err=%v", operations, listErr)
	}
}

func TestExecuteResourceActionCompletesAuditAfterRequestCancellation(t *testing.T) {
	connector := &managementConnector{waitForCancellation: true, started: make(chan struct{})}
	service, dataStore, resource := createManagementTestResource(t, connector)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := service.ExecuteResourceAction(ctx, resource.ID, "enable")
		result <- err
	}()
	<-connector.started
	cancel()
	err := <-result
	var actionErr *ManagementActionError
	if !errors.As(err, &actionErr) || actionErr.Code != "request_canceled" {
		t.Fatalf("unexpected cancellation result: %v", err)
	}
	operations, listErr := dataStore.ListManagementOperations(context.Background(), resource.ID, 10)
	if listErr != nil || len(operations) != 1 || operations[0].Status != domain.ManagementOperationFailed || operations[0].ErrorCode != "request_canceled" {
		t.Fatalf("canceled action left an incomplete audit: %+v err=%v", operations, listErr)
	}
}

func TestCompleteManagementOperationRetriesTransientStoreFailures(t *testing.T) {
	completion := domain.ManagementOperationCompletion{
		OperationID: "4c940f2b-3e6a-48fb-a86b-270e6b7eb66b",
		Status:      domain.ManagementOperationSucceeded,
		FinishedAt:  time.Now().UTC(),
	}
	for _, transient := range []error{store.ErrUnavailable, context.Canceled, context.DeadlineExceeded} {
		t.Run(transient.Error(), func(t *testing.T) {
			dataStore := &managementCompletionStore{
				Store:  store.NewMemory(),
				errors: []error{transient, transient},
			}
			service := &Service{store: dataStore}
			if err := service.completeManagementOperation(completion); err != nil {
				t.Fatalf("complete management operation: %v", err)
			}
			if dataStore.calls != managementCompletionAttempts || len(dataStore.completions) != managementCompletionAttempts {
				t.Fatalf("completion attempts = %d, want %d", dataStore.calls, managementCompletionAttempts)
			}
		})
	}
}

func TestCompleteManagementOperationRetryIsBoundedAndSkipsConflicts(t *testing.T) {
	completion := domain.ManagementOperationCompletion{
		OperationID: "ca18cbcd-5e9c-419f-a025-bb70bb3cc184",
		Status:      domain.ManagementOperationFailed,
		FinishedAt:  time.Now().UTC(),
		ErrorCode:   "upstream_timeout",
	}
	allUnavailable := &managementCompletionStore{
		Store: store.NewMemory(),
		errors: []error{
			store.ErrUnavailable,
			store.ErrUnavailable,
			store.ErrUnavailable,
			store.ErrUnavailable,
		},
	}
	service := &Service{store: allUnavailable}
	if err := service.completeManagementOperation(completion); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("expected unavailable result, got %v", err)
	}
	if allUnavailable.calls != managementCompletionAttempts {
		t.Fatalf("completion retries were not bounded: calls=%d", allUnavailable.calls)
	}

	conflict := &managementCompletionStore{Store: store.NewMemory(), errors: []error{store.ErrConflict}}
	service = &Service{store: conflict}
	if err := service.completeManagementOperation(completion); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected conflict result, got %v", err)
	}
	if conflict.calls != 1 {
		t.Fatalf("conflict was retried: calls=%d", conflict.calls)
	}
}

func createManagementTestResource(t *testing.T, connector *managementConnector) (*Service, *store.Memory, domain.ExternalResource) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x71}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	service := NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "Managed NewAPI",
		BaseURL:    "https://newapi.example.test",
		Credential: connectors.Credential{"access_token": "action-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "management-test", 3, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Stream != domain.CollectionStreamResources {
			if err := dataStore.ReleaseCollectionJobs(context.Background(), []domain.CollectionJob{job}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		finishedAt := time.Now().UTC()
		if err := dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
			Job: job, Worker: job.LeaseOwner, StartedAt: finishedAt.Add(-time.Second), FinishedAt: finishedAt,
			Resources: &domain.ResourceCollection{
				Kind: "channel", CollectedAt: finishedAt,
				Resources: []domain.ExternalResource{{
					Kind: "channel", ExternalID: "42", DisplayName: "Managed channel", Status: "disabled",
					Attributes: map[string]any{"enabled": false},
				}},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("managed resource not created: %+v err=%v", page, err)
	}
	return service, dataStore, page.Items[0]
}

func TestProbeDoesNotOverwriteChangedConfiguration(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{0x42}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	connector := blockingConnector{started: make(chan struct{}), release: make(chan struct{})}
	service := NewService(store.NewMemory(), box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "Edge",
		BaseURL:    "https://old.example.com",
		Credential: connectors.Credential{"access_token": "secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	probeErr := make(chan error, 1)
	go func() {
		_, err := service.ProbeInstance(context.Background(), instance.ID)
		probeErr <- err
	}()
	<-connector.started

	newURL := "https://new.example.com"
	updated, err := service.UpdateInstance(context.Background(), instance.ID, UpdateInstanceInput{BaseURL: &newURL})
	if err != nil {
		t.Fatal(err)
	}
	close(connector.release)
	if err := <-probeErr; !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected stale probe conflict, got %v", err)
	}

	stored, err := service.GetInstance(context.Background(), instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.BaseURL != newURL || stored.ConfigRevision != updated.ConfigRevision {
		t.Fatalf("stale probe overwrote configuration: %#v", stored)
	}
	if stored.Status != domain.HealthUnknown || len(stored.Capabilities) != 0 {
		t.Fatalf("stale probe overwrote health snapshot: %#v", stored)
	}
}

func TestCollectProbePropagatesInfrastructureAndContextErrors(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{0x55}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	instance := domain.Instance{ID: "instance", Kind: domain.PlatformNewAPI}
	for _, expected := range []error{store.ErrUnavailable, context.Canceled, context.DeadlineExceeded} {
		t.Run(expected.Error(), func(t *testing.T) {
			dataStore := credentialErrorStore{Store: store.NewMemory(), err: expected}
			service := NewService(dataStore, box, connectors.NewRegistry(healthyConnector{}), false)
			_, probeErr := service.collectProbe(context.Background(), instance)
			if !errors.Is(probeErr, expected) {
				t.Fatalf("expected %v, got %v", expected, probeErr)
			}
		})
	}
}

func TestResourceCollectionDoesNotInvokeHealthProbe(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{0x61}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	probeCalls := 0
	connector := collectionConnector{kind: domain.PlatformSub2API, probeCalls: &probeCalls}
	service := NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind:       domain.PlatformSub2API,
		Name:       "Sub2API",
		BaseURL:    "https://sub2api.example.com",
		Credential: connectors.Credential{"api_key": "test-only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "worker", 3, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var resourceJob domain.CollectionJob
	otherJobs := make([]domain.CollectionJob, 0, 2)
	for _, job := range jobs {
		if job.Stream == domain.CollectionStreamResources {
			resourceJob = job
		} else {
			otherJobs = append(otherJobs, job)
		}
	}
	if resourceJob.InstanceID != instance.ID {
		t.Fatalf("resource job not claimed: %+v", jobs)
	}
	if err := dataStore.ReleaseCollectionJobs(context.Background(), otherJobs); err != nil {
		t.Fatal(err)
	}
	if err := service.RunCollectionJob(context.Background(), resourceJob, "worker"); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 0 {
		t.Fatalf("resource collection invoked Probe %d times", probeCalls)
	}
}

func TestUnsupportedCollectionRecordsFailureWithoutChangingHealth(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte{0x62}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	memory := store.NewMemory()
	probeCalls := 0
	connector := probeOnlyConnector{kind: domain.PlatformNewAPI, probeCalls: &probeCalls}
	service := NewService(memory, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "Edge",
		BaseURL:    "https://newapi.example.com",
		Credential: connectors.Credential{"access_token": "test-only", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder := &completionStore{Store: memory}
	service.store = recorder
	err = service.RunCollectionJob(context.Background(), domain.CollectionJob{
		InstanceID:             instance.ID,
		Stream:                 domain.CollectionStreamResources,
		ExpectedConfigRevision: instance.ConfigRevision,
		LeaseOwner:             "lease",
		LeaseUntil:             time.Now().Add(time.Minute),
	}, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recorder.completion.CollectorError, "not supported") {
		t.Fatalf("unexpected collector failure: %+v", recorder.completion)
	}
	stored, err := memory.GetInstance(context.Background(), instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != domain.HealthUnknown || probeCalls != 0 {
		t.Fatalf("unsupported collection changed health: %+v probeCalls=%d", stored, probeCalls)
	}
}

func TestUsageReportAggregatesSubdailyBucketsByUTCDay(t *testing.T) {
	dataStore := usageReportStore{buckets: []domain.UsageBucket{
		{
			MeasurementLayer: domain.MeasurementUpstream,
			BucketStart:      time.Date(2026, 7, 14, 12, 20, 0, 0, time.UTC),
			Attempts:         4,
			Successes:        3,
			Errors:           1,
		},
		{
			MeasurementLayer: domain.MeasurementUpstream,
			BucketStart:      time.Date(2026, 7, 14, 12, 30, 0, 0, time.UTC),
			Attempts:         6,
			Successes:        4,
			Errors:           2,
		},
		{
			MeasurementLayer: domain.MeasurementUpstream,
			BucketStart:      time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC),
			Attempts:         10,
			InputTokens:      100,
		},
	}}
	service := NewService(dataStore, nil, nil, false)
	service.now = func() time.Time { return time.Date(2026, 7, 15, 1, 0, 0, 0, time.UTC) }
	report, err := service.UsageReport(context.Background(), domain.UsageFilter{
		Layer: domain.MeasurementUpstream,
		From:  time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		To:    time.Date(2026, 7, 16, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Points) != 2 {
		t.Fatalf("usage points = %d, want 2", len(report.Points))
	}
	first := report.Points[0]
	if !first.Timestamp.Equal(time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)) || first.UpstreamAttempts != 10 || first.Errors != 3 {
		t.Fatalf("unexpected first daily point: %+v", first)
	}
	upstream := report.Summaries[1]
	if upstream.Attempts != 20 || upstream.Successes != 7 || upstream.Errors != 3 || upstream.InputTokens != 100 {
		t.Fatalf("unexpected upstream summary: %+v", upstream)
	}
}

func TestUsageReportMarksExpectedMetricWithoutBuckets(t *testing.T) {
	lastSuccess := time.Date(2026, 7, 15, 0, 50, 0, 0, time.UTC)
	dataStore := usageReportStore{report: &domain.UsageReport{
		Summaries:         []domain.UsageLayerSummary{{Layer: domain.MeasurementEdge}, {Layer: domain.MeasurementUpstream}},
		PreviousSummaries: []domain.UsageLayerSummary{{Layer: domain.MeasurementEdge}, {Layer: domain.MeasurementUpstream}},
		Points:            []domain.UsagePoint{},
		Sources: []domain.UsageSourceSummary{{
			InstanceID:       "cpa-instance",
			InstanceName:     "CPA",
			Kind:             domain.PlatformCLIProxyAPI,
			Layer:            domain.MeasurementUpstream,
			AvailableMetrics: []string{},
			QualityFlags:     map[string]any{},
			MetricBuckets:    map[string]int{},
			LastSuccessAt:    &lastSuccess,
		}},
	}}
	service := NewService(dataStore, nil, nil, false)
	report, err := service.UsageReport(context.Background(), domain.UsageFilter{
		From: time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Sources[0].DataState != "supported_no_data" || !hasMetric(report.Sources[0].AvailableMetrics, "attempts") {
		t.Fatalf("unexpected CPA source availability: %+v", report.Sources[0])
	}
	var attempts, tokens *domain.UsageMetricCoverage
	for index := range report.MetricCoverage {
		coverage := &report.MetricCoverage[index]
		if coverage.Layer != domain.MeasurementUpstream {
			continue
		}
		switch coverage.Metric {
		case "attempts":
			attempts = coverage
		case "total_tokens":
			tokens = coverage
		}
	}
	if attempts == nil || attempts.State != "supported_no_data" || attempts.TotalSources != 1 {
		t.Fatalf("unexpected attempts coverage: %+v", attempts)
	}
	if tokens == nil || tokens.State != "unavailable" {
		t.Fatalf("unexpected token coverage: %+v", tokens)
	}
}
