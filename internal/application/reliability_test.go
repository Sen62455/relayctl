package application

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestBuildReliabilityReportUsesEdgePrimaryMetricsAndKeepsMissingValuesMissing(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	edgeID, upstreamID := "edge", "upstream"
	observations := make([]domain.RequestObservation, 0, 103)
	for index := 0; index < 100; index++ {
		latency := int64(index + 1)
		outcome, class := domain.RequestOutcomeSuccess, domain.ErrorClassNone
		if index >= 95 {
			outcome, class = domain.RequestOutcomeError, domain.ErrorClassUpstream
		}
		observations = append(observations, reliabilityObservation(edgeID, domain.MeasurementEdge, to.Add(-time.Duration(100-index)*time.Minute), outcome, class, &latency))
	}
	unknown := reliabilityObservation(edgeID, domain.MeasurementEdge, to.Add(-30*time.Second), domain.RequestOutcomeUnknown, domain.ErrorClassUnknown, nil)
	observations = append(observations, unknown)
	upstream := reliabilityObservation(upstreamID, domain.MeasurementUpstream, to.Add(-29*time.Second), domain.RequestOutcomeSuccess, domain.ErrorClassNone, nil)
	observations = append(observations, upstream)

	report := buildReliabilityReport(reliabilityInput{
		filter: domain.ReliabilityFilter{From: to.Add(-2 * time.Hour), To: to}, generatedAt: to,
		policy: defaultTestSLO(to), observations: observations,
		instances: []domain.Instance{
			{ID: edgeID, Name: "NewAPI", Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge, CollectionIntervalS: 60},
			{ID: upstreamID, Name: "CPA", Kind: domain.PlatformCLIProxyAPI, MeasurementLayer: domain.MeasurementUpstream, CollectionIntervalS: 60},
		},
	})
	if report.PrimaryLayer != domain.MeasurementEdge || report.Metrics.Requests != 101 || report.Metrics.KnownOutcomes != 100 || report.Metrics.Errors != 5 {
		t.Fatalf("unexpected primary metrics: layer=%s metrics=%+v", report.PrimaryLayer, report.Metrics)
	}
	if report.Metrics.LatencySamples != 100 || report.Metrics.P50LatencyMS == nil || *report.Metrics.P50LatencyMS != 50 ||
		report.Metrics.P95LatencyMS == nil || *report.Metrics.P95LatencyMS != 95 ||
		report.Metrics.P99LatencyMS == nil || *report.Metrics.P99LatencyMS != 99 {
		t.Fatalf("unexpected latency metrics: %+v", report.Metrics)
	}
	if report.Metrics.ErrorRatePercent == nil || *report.Metrics.ErrorRatePercent != 5 {
		t.Fatalf("unknown outcome changed the error denominator: %+v", report.Metrics)
	}
}

func TestRequestCorrelationDistinguishesExactAndEstimatedConfidence(t *testing.T) {
	base := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	edgeExact := reliabilityObservation("edge", domain.MeasurementEdge, base, domain.RequestOutcomeSuccess, domain.ErrorClassNone, int64Pointer(120))
	edgeExact.UpstreamFingerprint = strings.Repeat("a", 64)
	upstreamExact := reliabilityObservation("cpa", domain.MeasurementUpstream, base.Add(20*time.Millisecond), domain.RequestOutcomeSuccess, domain.ErrorClassNone, int64Pointer(100))
	upstreamExact.RequestFingerprint = strings.Repeat("a", 64)
	edgeEstimated := reliabilityObservation("edge", domain.MeasurementEdge, base.Add(time.Minute), domain.RequestOutcomeError, domain.ErrorClassRateLimit, int64Pointer(300))
	edgeEstimated.Model = "gpt-5"
	upstreamEstimated := reliabilityObservation("sub", domain.MeasurementUpstream, base.Add(time.Minute+400*time.Millisecond), domain.RequestOutcomeError, domain.ErrorClassRateLimit, int64Pointer(250))
	upstreamEstimated.Model = "gpt-5"

	correlations := correlateRequests([]domain.RequestObservation{edgeExact, upstreamExact, edgeEstimated, upstreamEstimated}, []domain.TopologyRelation{{
		Type: domain.TopologyRelationRoutesTo, SourceInstanceID: "edge", TargetInstanceID: "sub", Enabled: true,
	}})
	if len(correlations) != 2 {
		t.Fatalf("correlations = %d, want 2: %+v", len(correlations), correlations)
	}
	var exact, estimated *domain.RequestCorrelation
	for index := range correlations {
		if correlations[index].Estimated {
			estimated = &correlations[index]
		} else {
			exact = &correlations[index]
		}
	}
	if exact == nil || exact.Confidence != domain.ConfidenceExact || exact.Score != 1 {
		t.Fatalf("exact correlation was not preserved: %+v", exact)
	}
	if estimated == nil || estimated.Confidence != domain.ConfidenceHigh || estimated.Score >= 1 || !estimated.Estimated {
		t.Fatalf("estimated correlation confidence is misleading: %+v", estimated)
	}
	payload, err := json.Marshal(correlations)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), strings.Repeat("a", 64)) || strings.Contains(string(payload), "source-key-") {
		t.Fatalf("correlation response leaked an internal fingerprint or source key: %s", payload)
	}
}

func TestReliabilityAnomalyIncludesBaselineSamplesAndValues(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	values := make([]domain.RequestObservation, 0, 160)
	for index := 0; index < 120; index++ {
		values = append(values, reliabilityObservation("edge", domain.MeasurementEdge, to.Add(-7*time.Hour).Add(time.Duration(index)*3*time.Minute), domain.RequestOutcomeSuccess, domain.ErrorClassNone, int64Pointer(100)))
	}
	for index := 0; index < 40; index++ {
		outcome, class := domain.RequestOutcomeSuccess, domain.ErrorClassNone
		if index < 10 {
			outcome, class = domain.RequestOutcomeError, domain.ErrorClassUpstream
		}
		values = append(values, reliabilityObservation("edge", domain.MeasurementEdge, to.Add(-time.Hour).Add(time.Duration(index)*time.Minute), outcome, class, int64Pointer(100)))
	}
	anomalies := detectReliabilityAnomalies(values, to, "edge", "NewAPI")
	if len(anomalies) == 0 || anomalies[0].Type != "error_rate_spike" {
		t.Fatalf("error-rate anomaly was not detected: %+v", anomalies)
	}
	if anomalies[0].SampleCount != 40 || anomalies[0].BaselineSampleCount != 120 || anomalies[0].CurrentValue == nil || anomalies[0].BaselineValue == nil || anomalies[0].BaselineWindow != "previous_6h" {
		t.Fatalf("anomaly lacks auditable evidence: %+v", anomalies[0])
	}
}

func TestReliabilityCapacityForecastRequiresSpendEvidenceForZeroUSDBalance(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	instance := domain.Instance{ID: "edge", Name: "NewAPI", Kind: domain.PlatformNewAPI}
	channel := domain.ExternalResource{
		ID: "channel-resource", InstanceID: instance.ID, Kind: "channel", ExternalID: "7", DisplayName: "Upstream channel",
		Attributes: map[string]any{"balanceUsd": float64(0)},
	}
	if forecasts := reliabilityCapacityForecasts([]domain.ExternalResource{channel}, []domain.Instance{instance}, nil, nil, to); len(forecasts) != 0 {
		t.Fatalf("unrefreshed zero balance created a false critical forecast: %+v", forecasts)
	}

	usage := []domain.UsageBucket{{
		InstanceID: instance.ID, SourceStream: "usage_dimensions", BucketStart: to.Add(-24 * time.Hour),
		CostMicrounits: 1_000_000, Currency: "USD", AvailableMetrics: []string{"cost_microunits"},
		Dimensions: map[string]any{"channelExternalId": "7"},
	}}
	forecasts := reliabilityCapacityForecasts([]domain.ExternalResource{channel}, []domain.Instance{instance}, nil, usage, to)
	if len(forecasts) != 1 || forecasts[0].State != "critical" || forecasts[0].HoursRemaining == nil || *forecasts[0].HoursRemaining != 0 {
		t.Fatalf("zero balance with observed spend was not treated as exhausted: %+v", forecasts)
	}
}

func TestReliabilityReportDisclosesAdaptiveSub2APILookback(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	observation := reliabilityObservation("sub", domain.MeasurementUpstream, to.Add(-time.Minute), domain.RequestOutcomeSuccess, domain.ErrorClassNone, int64Pointer(120))
	observation.Dimensions["initialLookbackTruncated"] = true
	report := buildReliabilityReport(reliabilityInput{
		filter: domain.ReliabilityFilter{From: to.Add(-time.Hour), To: to}, generatedAt: to,
		policy: defaultTestSLO(to), observations: []domain.RequestObservation{observation},
		instances: []domain.Instance{{ID: "sub", Name: "Sub2API", Kind: domain.PlatformSub2API, MeasurementLayer: domain.MeasurementUpstream}},
	})
	joined := strings.Join(report.Notes, " ")
	if !strings.Contains(joined, "自适应缩短窗口") {
		t.Fatalf("report did not disclose high-volume initial lookback: %q", joined)
	}
}

func TestReliabilityReportDoesNotDuplicateSingleSourceAnomaly(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	values := make([]domain.RequestObservation, 0, 160)
	for index := 0; index < 120; index++ {
		values = append(values, reliabilityObservation("sub", domain.MeasurementUpstream, to.Add(-7*time.Hour).Add(time.Duration(index)*3*time.Minute), domain.RequestOutcomeSuccess, domain.ErrorClassNone, int64Pointer(100)))
	}
	for index := 0; index < 40; index++ {
		outcome, class := domain.RequestOutcomeSuccess, domain.ErrorClassNone
		if index < 10 {
			outcome, class = domain.RequestOutcomeError, domain.ErrorClassUpstream
		}
		values = append(values, reliabilityObservation("sub", domain.MeasurementUpstream, to.Add(-time.Hour).Add(time.Duration(index)*time.Minute), outcome, class, int64Pointer(100)))
	}
	report := buildReliabilityReport(reliabilityInput{
		filter: domain.ReliabilityFilter{From: to.Add(-24 * time.Hour), To: to}, generatedAt: to,
		policy: defaultTestSLO(to), observations: values,
		instances: []domain.Instance{{ID: "sub", Name: "Sub2API", Kind: domain.PlatformSub2API, MeasurementLayer: domain.MeasurementUpstream}},
	})
	if len(report.Anomalies) != 1 || report.Anomalies[0].InstanceName != "Sub2API" {
		t.Fatalf("single-source anomaly was duplicated or lost its owner: %+v", report.Anomalies)
	}
}

func TestBuildReliabilityReportCombinesHistoricalRollupsWithoutRecounting(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	latencyHistogram := make([]int64, len(reliabilityLatencyUpperBounds))
	latencyHistogram[4] = 50
	latencyHistogram[12] = 45
	latencyHistogram[17] = 5
	errorCounts := make([]int64, len(reliabilityRollupErrorClasses))
	errorCounts[6] = 10
	rollup := domain.RequestRollupHourly{
		InstanceID: "edge", InstanceName: "NewAPI", Kind: domain.PlatformNewAPI,
		MeasurementLayer: domain.MeasurementEdge, Source: domain.RequestSourceNewAPILogs,
		BucketStart: to.Add(-30 * time.Hour), Requests: 100, Successes: 90, Errors: 10,
		LatencySamples: 100, LatencyHistogram: latencyHistogram, ErrorClassCounts: errorCounts,
	}
	observations := make([]domain.RequestObservation, 0, 21)
	for index := 0; index < 20; index++ {
		latency := int64(100)
		outcome, class := domain.RequestOutcomeSuccess, domain.ErrorClassNone
		if index == 19 {
			outcome, class = domain.RequestOutcomeError, domain.ErrorClassRateLimit
		}
		observations = append(observations, reliabilityObservation("edge", domain.MeasurementEdge, to.Add(-time.Duration(index+1)*time.Minute), outcome, class, &latency))
	}
	observations = append(observations, reliabilityObservation("upstream", domain.MeasurementUpstream, to.Add(-time.Minute), domain.RequestOutcomeSuccess, domain.ErrorClassNone, nil))

	policy := defaultTestSLO(to)
	policy.WindowDays = 2
	report := buildReliabilityReport(reliabilityInput{
		filter: domain.ReliabilityFilter{From: to.Add(-48 * time.Hour), To: to}, generatedAt: to,
		policy: policy, observations: observations, rollups: []domain.RequestRollupHourly{rollup},
		instances: []domain.Instance{
			{ID: "edge", Name: "NewAPI", Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge},
			{ID: "upstream", Name: "CPA", Kind: domain.PlatformCLIProxyAPI, MeasurementLayer: domain.MeasurementUpstream},
		},
	})

	if report.PrimaryLayer != domain.MeasurementEdge || report.Metrics.Requests != 120 || report.Metrics.Successes != 109 || report.Metrics.Errors != 11 {
		t.Fatalf("historical rollup was omitted or recounted: layer=%s metrics=%+v", report.PrimaryLayer, report.Metrics)
	}
	if report.Metrics.P95LatencyMS == nil || *report.Metrics.P95LatencyMS != 4999 || report.Metrics.LatencySamples != 120 {
		t.Fatalf("merged latency histogram mismatch: %+v", report.Metrics)
	}
	pointRequests := int64(0)
	for _, point := range report.Points {
		pointRequests += point.Requests
	}
	if pointRequests != 120 || report.SLO.KnownOutcomes != 120 {
		t.Fatalf("points or SLO recounted data: points=%d slo=%+v", pointRequests, report.SLO)
	}
	if len(report.Errors) != 2 || report.Errors[0].Class != domain.ErrorClassUpstream || report.Errors[0].Count != 10 {
		t.Fatalf("rollup error classes were not merged: %+v", report.Errors)
	}
	if len(report.Sources) != 2 || report.Sources[0].InstanceID != "edge" || report.Sources[0].Requests != 120 {
		t.Fatalf("source totals do not include rollup: %+v", report.Sources)
	}
	if !strings.Contains(strings.Join(report.Notes, " "), "固定直方图估算") {
		t.Fatalf("rollup approximation was not disclosed: %+v", report.Notes)
	}
}

func TestRollupsBetweenOnlyIncludesCompleteHours(t *testing.T) {
	start := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	values := []domain.RequestRollupHourly{{BucketStart: start}, {BucketStart: start.Add(time.Hour)}}
	if got := rollupsBetween(values, start.Add(30*time.Minute), start.Add(90*time.Minute)); len(got) != 0 {
		t.Fatalf("partial boundary hours were included: %+v", got)
	}
	got := rollupsBetween(values, start.Add(30*time.Minute), start.Add(2*time.Hour))
	if len(got) != 1 || !got[0].BucketStart.Equal(start.Add(time.Hour)) {
		t.Fatalf("complete inner hour was not selected: %+v", got)
	}
	if got := rollupsBetween(values, start, start.Add(2*time.Hour)); len(got) != 2 {
		t.Fatalf("aligned range should include both hours: %+v", got)
	}
}

func TestReliabilityThroughputIncludesUnknownOutcomes(t *testing.T) {
	from := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	rollup := domain.RequestRollupHourly{
		BucketStart: from, Requests: 120, Unknowns: 120,
		LatencyHistogram: make([]int64, len(reliabilityLatencyUpperBounds)),
		ErrorClassCounts: make([]int64, len(reliabilityRollupErrorClasses)),
	}
	metrics := reliabilityMetricsWithRollups(nil, []domain.RequestRollupHourly{rollup}, from, from.Add(time.Hour))
	if metrics.KnownOutcomes != 0 || metrics.ThroughputPerMinute == nil || *metrics.ThroughputPerMinute != 2 {
		t.Fatalf("unknown requests disappeared from throughput: %+v", metrics)
	}
	points := reliabilityPointsWithRollups(nil, []domain.RequestRollupHourly{rollup}, from, from.Add(time.Hour))
	if len(points) != 1 || points[0].ThroughputPerMinute != 2 {
		t.Fatalf("unknown requests disappeared from time series: %+v", points)
	}
}

func reliabilityObservation(instanceID string, layer domain.MeasurementLayer, occurredAt time.Time, outcome, class string, latency *int64) domain.RequestObservation {
	return domain.RequestObservation{
		InstanceID: instanceID, InstanceName: instanceID, MeasurementLayer: layer,
		Source: "test", SourceKey: fmt.Sprintf("source-key-%s-%d", instanceID, occurredAt.UnixNano()),
		OccurredAt: occurredAt, Outcome: outcome, ErrorClass: class, ClassificationConfidence: domain.ConfidenceExact,
		LatencyMS: latency, Dimensions: map[string]any{},
	}
}

func defaultTestSLO(now time.Time) domain.SLOPolicy {
	return domain.SLOPolicy{ID: "global", Name: "Test", TargetPercent: 99, LatencyObjectiveMS: 3000, WindowDays: 1, UpdatedAt: now}
}

func int64Pointer(value int64) *int64 { return &value }
