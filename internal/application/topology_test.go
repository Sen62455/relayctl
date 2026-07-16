package application

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

func TestTopologyReportAttributesRouteMetricsAndCapacity(t *testing.T) {
	ctx := context.Background()
	dataStore := store.NewMemory()
	box, err := secretbox.New(bytes.Repeat([]byte{0x52}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(dataStore, box, connectors.NewRegistry(), false)
	now := time.Now().UTC()
	service.now = func() time.Time { return now }

	edge := createTopologyTestInstance(t, service, domain.PlatformNewAPI, "Edge", "https://edge.topology.test")
	upstream := createTopologyTestInstance(t, service, domain.PlatformCLIProxyAPI, "CPA", "https://cpa.topology.test")
	for _, instance := range []domain.Instance{edge, upstream} {
		if _, err := dataStore.SaveProbeResult(ctx, domain.ProbeRecord{
			InstanceID: instance.ID, ExpectedConfigRevision: instance.ConfigRevision,
			Probe: domain.ProbeResult{Status: domain.HealthHealthy, CheckedAt: now},
		}); err != nil {
			t.Fatal(err)
		}
		if err := dataStore.ScheduleCollections(ctx, instance.ID, []string{domain.CollectionStreamResources, domain.CollectionStreamUsage}, time.Now().Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := dataStore.ClaimCollectionJobs(ctx, "topology-test", 20, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		completion := domain.DataCollectionCompletion{Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now}
		switch {
		case job.InstanceID == edge.ID && job.Stream == domain.CollectionStreamResources:
			completion.Resources = &domain.ResourceCollection{Kind: "channel", CollectedAt: now, Resources: []domain.ExternalResource{{
				Kind: "channel", ExternalID: "42", DisplayName: "CPA channel", Status: "enabled", Attributes: map[string]any{"enabled": true},
			}}}
		case job.InstanceID == upstream.ID && job.Stream == domain.CollectionStreamResources:
			completion.Resources = &domain.ResourceCollection{Kind: "auth_file", CollectedAt: now, Resources: []domain.ExternalResource{{
				Kind: "auth_file", ExternalID: "auth-1", DisplayName: "Account A", Status: "active", Attributes: map[string]any{"available": true},
			}}}
		case job.InstanceID == edge.ID && job.Stream == domain.CollectionStreamUsage:
			completion.Usage = &domain.UsageCollection{CollectedAt: now, Buckets: []domain.UsageBucket{
				{MeasurementLayer: domain.MeasurementEdge, SourceStream: "usage", SourceKey: "edge-total", BucketStart: now.Add(-time.Hour), BucketEnd: now, Requests: 100, Successes: 100, CostMicrounits: 2_000_000, AvailableMetrics: []string{"requests", "successes", "cost_microunits"}},
				{MeasurementLayer: domain.MeasurementEdge, SourceStream: "usage_dimensions", SourceKey: "edge-channel", BucketStart: now.Add(-time.Hour), BucketEnd: now, Requests: 100, Successes: 96, Errors: 4, CostMicrounits: 2_000_000, AvailableMetrics: []string{"requests", "successes", "errors", "cost_microunits"}, Dimensions: map[string]any{"channelExternalId": "42"}},
			}, SnapshotRanges: []domain.UsageSnapshotRange{{SourceStream: "usage_dimensions", From: now.Add(-time.Hour), To: now}}}
		case job.InstanceID == upstream.ID && job.Stream == domain.CollectionStreamUsage:
			completion.Usage = &domain.UsageCollection{CollectedAt: now, Buckets: []domain.UsageBucket{{
				MeasurementLayer: domain.MeasurementUpstream, SourceStream: "api_key_usage", SourceKey: "upstream-total", BucketStart: now.Add(-time.Hour), BucketEnd: now,
				Attempts: 120, Successes: 110, Errors: 10, CostMicrounits: 1_500_000, AvailableMetrics: []string{"attempts", "successes", "errors", "cost_microunits"},
			}}}
		default:
			continue
		}
		if err := dataStore.CompleteDataCollection(ctx, completion); err != nil {
			t.Fatalf("complete %s/%s: %v", job.InstanceID, job.Stream, err)
		}
	}
	page, err := dataStore.ListResources(ctx, domain.ResourceFilter{InstanceID: edge.ID, Kind: "channel", Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("edge channel: %+v err=%v", page, err)
	}
	relation, err := service.CreateTopologyRelation(ctx, CreateTopologyRelationInput{
		Type: domain.TopologyRelationRoutesTo, SourceInstanceID: edge.ID,
		SourceResourceID: page.Items[0].ID, TargetInstanceID: upstream.ID, TrafficSharePercent: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := service.TopologyReport(ctx, domain.TopologyFilter{From: now.Add(-24 * time.Hour), To: now.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Chains) != 1 || report.Chains[0].Relation.ID != relation.ID {
		t.Fatalf("unexpected chains: %+v", report.Chains)
	}
	chain := report.Chains[0]
	if chain.Metrics.EdgeRequests.Value != 100 || chain.Metrics.UpstreamAttempts.Value != 120 {
		t.Fatalf("unexpected attributed volume: %+v", chain.Metrics)
	}
	if math.Abs(chain.Metrics.RetryAmplification.Value-1.2) > 0.0001 || chain.Metrics.RetryAmplification.State != domain.TopologyMetricObserved {
		t.Fatalf("unexpected retry amplification: %+v", chain.Metrics.RetryAmplification)
	}
	if math.Abs(chain.Metrics.EntrySuccessRate.Value-96) > 0.0001 {
		t.Fatalf("unexpected edge success rate: %+v", chain.Metrics.EntrySuccessRate)
	}
	if chain.Capacity.TotalResources != 1 || chain.Capacity.AvailableResources != 1 {
		t.Fatalf("unexpected capacity: %+v", chain.Capacity)
	}
	if chain.Status != "healthy" || len(chain.Faults) != 0 {
		t.Fatalf("unexpected chain health: status=%s faults=%+v", chain.Status, chain.Faults)
	}
}

func TestTopologyRelationValidation(t *testing.T) {
	ctx := context.Background()
	dataStore := store.NewMemory()
	box, _ := secretbox.New(bytes.Repeat([]byte{0x53}, secretbox.KeySize), 1)
	service := NewService(dataStore, box, connectors.NewRegistry(), false)
	edge := createTopologyTestInstance(t, service, domain.PlatformNewAPI, "Edge", "https://edge.validation.test")
	cpa := createTopologyTestInstance(t, service, domain.PlatformCLIProxyAPI, "CPA", "https://cpa.validation.test")
	sub := createTopologyTestInstance(t, service, domain.PlatformSub2API, "Sub", "https://sub.validation.test")

	if _, err := service.CreateTopologyRelation(ctx, CreateTopologyRelationInput{
		Type: domain.TopologyRelationManages, SourceInstanceID: edge.ID, TargetInstanceID: cpa.ID,
	}); err == nil {
		t.Fatal("expected invalid manages relation")
	}
	if _, err := service.CreateTopologyRelation(ctx, CreateTopologyRelationInput{
		Type: domain.TopologyRelationRoutesTo, SourceInstanceID: edge.ID, TargetInstanceID: cpa.ID, TrafficSharePercent: 60,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateTopologyRelation(ctx, CreateTopologyRelationInput{
		Type: domain.TopologyRelationRoutesTo, SourceInstanceID: edge.ID, TargetInstanceID: sub.ID, TrafficSharePercent: 50,
	}); err == nil {
		t.Fatal("expected traffic share conflict")
	}
}

func TestTopologyUsesCPAMPUsageAuthorityForManagedTarget(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	edge := domain.Instance{ID: "edge", Kind: domain.PlatformNewAPI, Name: "Edge", MeasurementLayer: domain.MeasurementEdge, Enabled: true, Status: domain.HealthHealthy}
	target := domain.Instance{ID: "cpa", Kind: domain.PlatformCLIProxyAPI, Name: "CPA", MeasurementLayer: domain.MeasurementUpstream, Enabled: true, Status: domain.HealthHealthy}
	manager := domain.Instance{ID: "cpamp", Kind: domain.PlatformCPAMP, Name: "CPAMP", MeasurementLayer: domain.MeasurementUpstream, Enabled: true, Status: domain.HealthHealthy}
	snapshot := domain.TopologySnapshot{
		Instances: []domain.Instance{edge, target, manager},
		Relations: []domain.TopologyRelation{
			{ID: "manages", Type: domain.TopologyRelationManages, SourceInstanceID: manager.ID, TargetInstanceID: target.ID, Enabled: true},
			{ID: "route", Type: domain.TopologyRelationRoutesTo, SourceInstanceID: edge.ID, SourceResourceID: "channel", TargetInstanceID: target.ID, Enabled: true, TrafficSharePercent: 100},
		},
		Capacities: []domain.TopologyCapacity{{InstanceID: target.ID, InstanceName: target.Name, Kind: target.Kind, TotalResources: 2, AvailableResources: 2}},
		Usage: []domain.TopologyUsageSlice{
			{InstanceID: edge.ID, ResourceID: "channel", Layer: domain.MeasurementEdge, Metrics: domain.UsageMetricSet{Requests: 100}, AvailableMetrics: []string{"requests"}},
			{InstanceID: target.ID, Layer: domain.MeasurementUpstream, Metrics: domain.UsageMetricSet{Attempts: 999}, AvailableMetrics: []string{"attempts"}},
			{InstanceID: manager.ID, Layer: domain.MeasurementUpstream, Metrics: domain.UsageMetricSet{Attempts: 120}, AvailableMetrics: []string{"attempts"}},
		},
		Streams: []domain.CollectionStreamStatus{{InstanceID: manager.ID, Stream: domain.CollectionStreamUsage, State: "fresh"}},
	}
	report := buildTopologyReport(snapshot, domain.TopologyFilter{From: now.Add(-time.Hour), To: now}, now)
	if len(report.Chains) != 1 || report.Chains[0].Target.ID != target.ID || report.Chains[0].Metrics.UpstreamAttempts.Value != 120 {
		t.Fatalf("route did not use CPAMP authority: %+v", report.Chains)
	}
	if len(report.Capacities) != 1 || report.Capacities[0].InstanceID != target.ID || report.Capacities[0].Usage.Attempts != 120 || report.Capacities[0].LoadPerAvailable.Value != 60 {
		t.Fatalf("capacity did not use CPAMP authority: %+v", report.Capacities)
	}
}

func createTopologyTestInstance(t *testing.T, service *Service, kind domain.PlatformKind, name, baseURL string) domain.Instance {
	t.Helper()
	credential := connectors.Credential{}
	switch kind {
	case domain.PlatformNewAPI:
		credential = connectors.Credential{"access_token": "test", "user_id": "1"}
	case domain.PlatformCLIProxyAPI:
		credential = connectors.Credential{"management_key": "test"}
	case domain.PlatformSub2API:
		credential = connectors.Credential{"api_key": "test"}
	case domain.PlatformCPAMP:
		credential = connectors.Credential{"admin_key": "test"}
	}
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{Kind: kind, Name: name, BaseURL: baseURL, Credential: credential})
	if err != nil {
		t.Fatal(err)
	}
	return instance
}
