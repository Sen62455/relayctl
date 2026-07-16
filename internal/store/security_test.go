package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryAdministratorCanManageNonOwnerUsers(t *testing.T) {
	roles, err := NewMemory().ListRoles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range roles {
		if role.ID == domain.RoleAdmin {
			for _, permission := range role.Permissions {
				if permission == domain.PermissionUsersManage {
					return
				}
			}
			t.Fatal("administrator lacks users.manage")
		}
	}
	t.Fatal("administrator role is missing")
}

func TestMemoryConcurrentOwnerDemotionPreservesOneOwner(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	owners := []domain.User{
		{ID: "owner-1", Username: "owner1", DisplayName: "Owner 1", PasswordHash: "hash", RoleID: domain.RoleOwner, Enabled: true, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "owner-2", Username: "owner2", DisplayName: "Owner 2", PasswordHash: "hash", RoleID: domain.RoleOwner, Enabled: true, Revision: 1, CreatedAt: now, UpdatedAt: now},
	}
	if _, err := memory.CreateInitialOwner(context.Background(), owners[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.CreateUser(context.Background(), owners[1]); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, owner := range owners {
		workers.Add(1)
		go func(owner domain.User) {
			defer workers.Done()
			<-start
			owner.Enabled = false
			owner.UpdatedAt = now.Add(time.Second)
			_, err := memory.UpdateUser(context.Background(), owner)
			results <- err
		}(owner)
	}
	close(start)
	workers.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		}
	}
	users, err := memory.ListUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	enabledOwners := 0
	for _, user := range users {
		if user.Enabled && user.RoleID == domain.RoleOwner {
			enabledOwners++
		}
	}
	if succeeded != 1 || enabledOwners != 1 {
		t.Fatalf("succeeded=%d enabledOwners=%d", succeeded, enabledOwners)
	}
}

func TestMemorySecurityMutationRejectsInvalidAuditAtomically(t *testing.T) {
	memory := NewMemory()
	now := time.Now().UTC()
	owner := domain.User{ID: "owner-1", Username: "owner1", DisplayName: "Owner", PasswordHash: strings.Repeat("a", 64), RoleID: domain.RoleOwner, Enabled: true, Revision: 1, CreatedAt: now, UpdatedAt: now}
	if _, err := memory.CreateInitialOwner(context.Background(), owner); err != nil {
		t.Fatal(err)
	}
	user := domain.User{ID: "viewer-1", Username: "viewer1", DisplayName: "Viewer", PasswordHash: strings.Repeat("b", 64), RoleID: domain.RoleViewer, Enabled: true, Revision: 1, CreatedBy: owner.ID, CreatedAt: now, UpdatedAt: now}
	audit := domain.SecurityAuditEvent{ActorType: "user", ActorID: owner.ID, ActorName: owner.Username, Action: "users.create", TargetType: "user", TargetID: user.ID, Outcome: "succeeded", Details: map[string]any{"invalid": func() {}}}
	if _, err := memory.CreateUserWithAudit(context.Background(), user, audit); err == nil {
		t.Fatal("invalid audit was accepted")
	}
	if _, err := memory.GetUser(context.Background(), user.ID); err == nil {
		t.Fatal("user mutation committed without a valid audit")
	}
}

func TestMemoryAPIClientUpdateAndRotationTokenBoundaries(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()
	now := time.Now().UTC()
	oldHash := []byte("old-api-client-token-hash-000001")
	client := domain.APIClient{
		ID: "client-1", Name: "Connector", TokenPrefix: "rctl_oldprefix", TokenHash: oldHash,
		Permissions: []string{domain.PermissionIntegrationsPush}, Enabled: true, Revision: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := memory.CreateAPIClient(ctx, client); err != nil {
		t.Fatal(err)
	}
	if err := memory.TouchAPIClient(ctx, client.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	ordinary := client
	ordinary.Name = "Renamed connector"
	ordinary.TokenPrefix = "rctl_injected"
	ordinary.TokenHash = []byte("injected-api-client-token-hash")
	ordinary.UpdatedAt = now.Add(2 * time.Minute)
	ordinary, err := memory.UpdateAPIClient(ctx, ordinary)
	if err != nil {
		t.Fatal(err)
	}
	if ordinary.TokenPrefix != client.TokenPrefix || string(ordinary.TokenHash) != string(oldHash) || ordinary.LastUsedAt == nil {
		t.Fatalf("ordinary update changed token state: %+v", ordinary)
	}
	if _, err := memory.GetAPIClientByTokenHash(ctx, oldHash, now); err != nil {
		t.Fatalf("ordinary update invalidated token: %v", err)
	}

	newHash := []byte("new-api-client-token-hash-000001")
	rotation := ordinary
	rotation.TokenPrefix = "rctl_newprefix"
	rotation.TokenHash = newHash
	rotation.UpdatedAt = now.Add(3 * time.Minute)
	invalidAudit := domain.SecurityAuditEvent{
		ActorType: "user", ActorID: "owner-1", ActorName: "owner", Action: "api_clients.rotate",
		TargetType: "api_client", TargetID: client.ID, Outcome: "succeeded", OccurredAt: rotation.UpdatedAt,
		Details: map[string]any{"invalid": func() {}},
	}
	if _, err := memory.RotateAPIClientWithAudit(ctx, rotation, invalidAudit); err == nil {
		t.Fatal("rotation with invalid audit succeeded")
	}
	if _, err := memory.GetAPIClientByTokenHash(ctx, oldHash, now); err != nil {
		t.Fatalf("invalid audit allowed token rotation: %v", err)
	}
	if _, err := memory.GetAPIClientByTokenHash(ctx, newHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid audit installed new token: %v", err)
	}
	validAudit := invalidAudit
	validAudit.Details = map[string]any{"tokenPrefix": rotation.TokenPrefix}
	rotated, err := memory.RotateAPIClientWithAudit(ctx, rotation, validAudit)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Revision != ordinary.Revision+1 || rotated.LastUsedAt != nil || rotated.TokenPrefix != rotation.TokenPrefix || string(rotated.TokenHash) != string(newHash) {
		t.Fatalf("unexpected rotated client: %+v", rotated)
	}
	if _, err := memory.GetAPIClientByTokenHash(ctx, oldHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old token survived rotation: %v", err)
	}
	if _, err := memory.GetAPIClientByTokenHash(ctx, newHash, now); err != nil {
		t.Fatalf("new token is unavailable: %v", err)
	}
	stale := rotation
	stale.TokenHash = []byte("third-api-client-token-hash-0001")
	if _, err := memory.RotateAPIClientWithAudit(ctx, stale, validAudit); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale rotation error=%v, want ErrConflict", err)
	}
	audits, err := memory.ListSecurityAudits(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(audits) != 1 || audits[0].Action != "api_clients.rotate" {
		t.Fatalf("rotation audits=%+v", audits)
	}
}

func TestMemoryIntegrationAndRetentionMutationsRejectInvalidAuditAtomically(t *testing.T) {
	ctx := context.Background()
	memory := NewMemory()
	now := time.Now().UTC()
	invalidAudit := domain.SecurityAuditEvent{
		ActorType: "api_client", ActorID: "connector-1", ActorName: "connector",
		Action: "integrations.publish", TargetType: "integration_events", TargetID: "batch",
		Outcome: "succeeded", OccurredAt: now, Details: map[string]any{"invalid": func() {}},
	}
	events := []domain.IntegrationEvent{{
		ID: "event-1", IdempotencyKey: "delivery-1", Type: "connector.health",
		OccurredAt: now, Severity: "info", Title: "Healthy", Attributes: map[string]any{},
	}}
	if _, err := memory.PublishIntegrationEventsWithAudit(ctx, "connector-1", events, now, invalidAudit); err == nil {
		t.Fatal("invalid audit was accepted for integration events")
	}
	validAudit := invalidAudit
	validAudit.Details = map[string]any{}
	result, err := memory.PublishIntegrationEventsWithAudit(ctx, "connector-1", events, now, validAudit)
	if err != nil || result.Accepted != 1 || result.Duplicates != 0 {
		t.Fatalf("integration event escaped the rolled-back publish: result=%+v err=%v", result, err)
	}

	before, err := memory.GetDataRetentionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changed := before
	changed.Enabled = !before.Enabled
	invalidAudit.ActorType = "user"
	invalidAudit.ActorID = "owner-1"
	invalidAudit.ActorName = "owner"
	invalidAudit.Action = "retention.update"
	invalidAudit.TargetType = "retention_policy"
	invalidAudit.TargetID = "global"
	if _, err := memory.UpdateDataRetentionPolicyWithAudit(ctx, changed, invalidAudit); err == nil {
		t.Fatal("invalid audit was accepted for retention policy update")
	}
	after, err := memory.GetDataRetentionPolicy(ctx)
	if err != nil || after != before {
		t.Fatalf("retention policy changed without its audit: before=%+v after=%+v err=%v", before, after, err)
	}

	auditsBefore, err := memory.ListSecurityAudits(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	invalidAudit.Action = "retention.run"
	if _, err := memory.RunDataRetentionWithAudit(ctx, now, invalidAudit); err == nil {
		t.Fatal("invalid audit was accepted for retention run")
	}
	auditsAfter, err := memory.ListSecurityAudits(ctx, 100)
	if err != nil || len(auditsAfter) != len(auditsBefore) {
		t.Fatalf("invalid retention run left an audit side effect: before=%d after=%d err=%v", len(auditsBefore), len(auditsAfter), err)
	}
}
