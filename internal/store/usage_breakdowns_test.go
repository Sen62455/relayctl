package store

import (
	"context"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryUsageBreakdownExcludesEmptyNewAPIDimensions(t *testing.T) {
	dataStore := NewMemory()
	current := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	instance := domain.Instance{
		ID:                  "model-only-newapi",
		Kind:                domain.PlatformNewAPI,
		MeasurementLayer:    domain.MeasurementEdge,
		Name:                "Model-only NewAPI",
		BaseURL:             "https://model-only.example.test",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 60,
		CreatedAt:           current,
		UpdatedAt:           current,
	}
	if _, err := dataStore.CreateInstance(context.Background(), instance, nil); err != nil {
		t.Fatal(err)
	}
	lastSuccess := current.Add(time.Hour)
	dataStore.mu.Lock()
	state := dataStore.collectors[collectorKey(instance.ID, domain.CollectionStreamUsage)]
	state.lastSuccess = &lastSuccess
	dataStore.collectors[collectorKey(instance.ID, domain.CollectionStreamUsage)] = state
	dataStore.usage["model-only"] = domain.UsageBucket{
		InstanceID:        instance.ID,
		MeasurementLayer:  domain.MeasurementEdge,
		SourceStream:      "usage_dimensions",
		SourceKey:         "internal-model-only-source",
		BucketStart:       current,
		BucketEnd:         current.Add(24 * time.Hour),
		Model:             "gpt-5.1",
		Requests:          11,
		TotalTokens:       1100,
		CostMicrounits:    110_000,
		AvailableMetrics:  []string{"requests", "successes", "total_tokens", "cost_microunits"},
		SourceNativeUnits: map[string]any{},
		QualityFlags:      map[string]any{},
		Dimensions: map[string]any{
			"channelExternalId": "0",
			"group":             "",
			"breakdown":         true,
		},
	}
	dataStore.mu.Unlock()

	baseFilter := domain.UsageBreakdownFilter{
		InstanceID:   instance.ID,
		Layer:        domain.MeasurementEdge,
		Metric:       "requests",
		From:         current,
		To:           current.Add(24 * time.Hour),
		PreviousFrom: current.Add(-24 * time.Hour),
		PreviousTo:   current,
		Limit:        10,
	}
	baseFilter.Dimension = "model"
	model, err := dataStore.AggregateUsageBreakdown(context.Background(), baseFilter)
	if err != nil {
		t.Fatal(err)
	}
	if model.State != "available" || model.TotalItems != 1 || model.Items[0].Label != "gpt-5.1" || model.CurrentTotal.Requests != 11 {
		t.Fatalf("unexpected model breakdown: %+v", model)
	}
	for _, dimension := range []string{"channel", "group"} {
		baseFilter.Dimension = dimension
		report, err := dataStore.AggregateUsageBreakdown(context.Background(), baseFilter)
		if err != nil {
			t.Fatal(err)
		}
		if report.State != "supported_no_data" || report.TotalItems != 0 || len(report.Items) != 0 {
			t.Fatalf("unexpected %s breakdown: %+v", dimension, report)
		}
	}
}
