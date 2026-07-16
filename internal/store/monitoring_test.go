package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestBuildResourcePageSerializesEmptyAssessmentReasonsAsArray(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	lastSuccess := now.Add(-time.Minute)
	page := buildResourcePage([]resourceRecord{{
		resource: domain.ExternalResource{
			ID:          "resource-1",
			InstanceID:  "instance-1",
			Kind:        "channel",
			ExternalID:  "1",
			DisplayName: "Healthy channel",
			Status:      "enabled",
			Attributes:  map[string]any{"enabled": true},
			LastSeenAt:  now,
		},
		stream: &domain.CollectionStreamStatus{
			Stream:                    domain.CollectionStreamResources,
			Enabled:                   true,
			InstanceEnabled:           true,
			CollectionIntervalSeconds: 300,
			LastSuccessAt:             &lastSuccess,
		},
	}}, domain.ResourceFilter{Limit: 25}, now)

	if len(page.Items) != 1 || page.Items[0].Assessment.Reasons == nil || len(page.Items[0].Assessment.Reasons) != 0 {
		t.Fatalf("expected a non-nil empty reasons list, got %+v", page.Items)
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"reasons":null`) || !strings.Contains(string(encoded), `"reasons":[]`) {
		t.Fatalf("unexpected resource assessment JSON: %s", encoded)
	}
}
