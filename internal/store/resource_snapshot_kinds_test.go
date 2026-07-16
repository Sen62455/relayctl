package store

import (
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryResourceSnapshotAtomicallyCoversMultipleKinds(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	instanceID := "instance"
	for _, resource := range []domain.ExternalResource{
		{Kind: "account", ExternalID: "a", DisplayName: "Account"},
		{Kind: "group", ExternalID: "g", DisplayName: "Old group"},
		{Kind: "auth_file", ExternalID: "h", DisplayName: "Unrelated"},
	} {
		key := memoryResourceKey(instanceID, resource.Kind, resource.ExternalID)
		resource.ID = memoryResourceID(key)
		resource.InstanceID = instanceID
		resource.FirstSeenAt = now.Add(-time.Hour)
		resource.LastSeenAt = now.Add(-time.Hour)
		resource.Attributes = map[string]any{}
		memory.resources[key] = resource
	}
	if err := memory.replaceResourceSnapshotLocked(instanceID, domain.ResourceCollection{
		Kinds: []string{"account", "group"}, CollectedAt: now,
		Resources: []domain.ExternalResource{{
			Kind: "group", ExternalID: "g", DisplayName: "Updated group", Status: "active", Attributes: map[string]any{"accountCount": 2},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	account := memory.resources[memoryResourceKey(instanceID, "account", "a")]
	group := memory.resources[memoryResourceKey(instanceID, "group", "g")]
	auth := memory.resources[memoryResourceKey(instanceID, "auth_file", "h")]
	if account.DeletedAt == nil {
		t.Fatal("missing account was not retired")
	}
	if group.DeletedAt != nil || group.DisplayName != "Updated group" || group.Status != "active" {
		t.Fatalf("group was not updated: %#v", group)
	}
	if auth.DeletedAt != nil || auth.DisplayName != "Unrelated" {
		t.Fatalf("uncovered resource kind was modified: %#v", auth)
	}
	if err := memory.replaceResourceSnapshotLocked(instanceID, domain.ResourceCollection{
		Kinds: []string{"group"}, Resources: []domain.ExternalResource{{Kind: "account", ExternalID: "other"}},
	}); err == nil {
		t.Fatal("resource outside covered kinds was accepted")
	}
}
