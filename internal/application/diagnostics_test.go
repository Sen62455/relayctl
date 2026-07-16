package application

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

func TestLinkCPAMPPluginCreatesInstanceAndManagementRelation(t *testing.T) {
	ctx := context.Background()
	dataStore := store.NewMemory()
	box, err := secretbox.New(bytes.Repeat([]byte{0x71}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(dataStore, box, connectors.NewRegistry(), false)
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	cpa := createTopologyTestInstance(t, service, domain.PlatformCLIProxyAPI, "CPA", "https://cpa.test")
	if err := dataStore.ScheduleCollections(ctx, cpa.ID, []string{domain.CollectionStreamResources}, time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(ctx, "diagnostic-test", 20, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.InstanceID != cpa.ID || job.Stream != domain.CollectionStreamResources {
			continue
		}
		if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
			Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
			Resources: &domain.ResourceCollection{Kind: "plugin", CollectedAt: now, Resources: []domain.ExternalResource{{
				Kind: "plugin", ExternalID: "cpamp", DisplayName: "CPA Manager Plus", Status: "active",
				Attributes: map[string]any{"pluginId": "cpamp", "recognizedCPAMP": true},
			}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(ctx, domain.ResourceFilter{InstanceID: cpa.ID, Kind: "plugin", Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("plugin resource: %+v err=%v", page, err)
	}
	result, err := service.LinkCPAMPPlugin(ctx, page.Items[0].ID, domain.CPAMPLinkRequest{
		Mode: "create", Name: "CPAMP", BaseURL: "https://cpamp.test", AdminKey: "cpamp-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Created || result.CPAMPInstance.Kind != domain.PlatformCPAMP ||
		result.Relation.Type != domain.TopologyRelationManages || result.Relation.TargetInstanceID != cpa.ID {
		t.Fatalf("unexpected CPAMP link: %+v", result)
	}
	report, err := service.Diagnostics(ctx, cpa.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Instances) != 1 || len(report.Instances[0].ManagementLinks) != 1 || len(report.Instances[0].Plugins) != 1 {
		t.Fatalf("diagnostics did not expose plugin relation: %+v", report.Instances)
	}
}
