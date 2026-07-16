package application

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/store"
)

const testOwnerPassword = "Owner-password-42!"

type delayedAuthSessionStore struct {
	store.Store
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

type standaloneAuditRejectingStore struct {
	store.Store
	calls int
}

func (s *standaloneAuditRejectingStore) RecordSecurityAudit(context.Context, domain.SecurityAuditEvent) error {
	s.calls++
	return errors.New("standalone audit writes are disabled")
}

type outcomeUnknownRetentionStore struct {
	store.Store
}

func (s *outcomeUnknownRetentionStore) RunDataRetentionWithAudit(context.Context, time.Time, domain.SecurityAuditEvent) (domain.RetentionResult, error) {
	return domain.RetentionResult{}, store.ErrOutcomeUnknown
}

func (s *delayedAuthSessionStore) CreateAuthSessionWithAudit(ctx context.Context, session domain.AuthSession, expectedUserRevision int64, audit domain.SecurityAuditEvent) error {
	s.once.Do(func() { close(s.started) })
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.Store.CreateAuthSessionWithAudit(ctx, session, expectedUserRevision, audit)
}

func TestSecuritySetupLoginLogoutAndLastOwnerProtection(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), SetupInput{
		Username: "owner", DisplayName: "Primary owner", Password: testOwnerPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	if owner.RoleID != domain.RoleOwner || len(owner.Permissions) == 0 {
		t.Fatalf("unexpected owner: %+v", owner)
	}
	if _, err := service.SetupOwner(context.Background(), SetupInput{Username: "second", DisplayName: "Second", Password: testOwnerPassword}); err == nil {
		t.Fatal("second setup owner was accepted")
	}
	if _, err := service.Login(context.Background(), LoginInput{Username: "owner", Password: "Wrong-password-42!"}); err == nil {
		t.Fatal("wrong password was accepted")
	}
	login, err := service.Login(context.Background(), LoginInput{Username: "OWNER", Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	principal, err := service.Authenticate(context.Background(), login.Token)
	if err != nil || principal.ID != owner.ID || !principal.HasPermission(domain.PermissionUsersManage) {
		t.Fatalf("unexpected authenticated principal: %+v err=%v", principal, err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), principal)
	if _, err := service.UpdateUser(ownerCtx, owner.ID, UpdateUserInput{
		DisplayName: owner.DisplayName, RoleID: owner.RoleID, Enabled: false,
		MustChangePassword: owner.MustChangePassword, Revision: owner.Revision,
	}); err == nil {
		t.Fatal("last owner was disabled")
	}
	if err := service.Logout(ownerCtx, principal.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(context.Background(), login.Token); err == nil {
		t.Fatal("logged-out session remained valid")
	}
}

func TestInitialOwnerCreationIsAtomic(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, username := range []string{"owner-a", "owner-b"} {
		workers.Add(1)
		go func(username string) {
			defer workers.Done()
			<-start
			_, err := service.SetupOwner(context.Background(), SetupInput{Username: username, DisplayName: username, Password: testOwnerPassword})
			results <- err
		}(username)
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
	users, err := service.ListUsers(context.Background())
	if err != nil || succeeded != 1 || len(users) != 1 {
		t.Fatalf("succeeded=%d users=%d err=%v", succeeded, len(users), err)
	}
}

func TestPasswordChangesRevokeSessionsAndRecordAudit(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), SetupInput{Username: "owner", DisplayName: "Owner", Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Login(context.Background(), LoginInput{Username: owner.Username, Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Login(context.Background(), LoginInput{Username: owner.Username, Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	ownerPrincipal, err := service.Authenticate(context.Background(), first.Token)
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), ownerPrincipal)
	_, rotated, err := service.ChangeOwnPassword(ownerCtx, ChangePasswordInput{CurrentPassword: testOwnerPassword, NewPassword: "Changed-owner-password-43!"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(context.Background(), first.Token); err == nil {
		t.Fatal("pre-change current session survived password rotation")
	}
	if _, err := service.Authenticate(context.Background(), second.Token); err == nil {
		t.Fatal("other session survived own password change")
	}
	rotatedPrincipal, err := service.Authenticate(context.Background(), rotated.Token)
	if err != nil || rotated.Token == first.Token || rotatedPrincipal.ID != owner.ID {
		t.Fatalf("rotated session is invalid: principal=%+v err=%v", rotatedPrincipal, err)
	}
	ownerCtx = identity.WithPrincipal(context.Background(), rotatedPrincipal)

	operator, err := service.CreateUser(ownerCtx, CreateUserInput{Username: "operator", DisplayName: "Operator", Password: "Operator-password-42!", RoleID: domain.RoleOperator})
	if err != nil {
		t.Fatal(err)
	}
	operatorLogin, err := service.Login(context.Background(), LoginInput{Username: operator.Username, Password: "Operator-password-42!"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ResetUserPassword(ownerCtx, operator.ID, ResetPasswordInput{Password: "Reset-operator-password-43!", Revision: operator.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(context.Background(), operatorLogin.Token); err == nil {
		t.Fatal("operator session survived an administrator password reset")
	}
	audits, err := service.ListSecurityAudits(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{"auth.change_password": false, "users.reset_password": false}
	for _, event := range audits {
		if _, ok := wanted[event.Action]; ok && event.Outcome == "succeeded" {
			wanted[event.Action] = true
		}
	}
	for action, found := range wanted {
		if !found {
			t.Fatalf("missing security audit %q", action)
		}
	}
}

func TestPasswordChangeRejectsLoginThatValidatedTheOldRevision(t *testing.T) {
	memory := store.NewMemory()
	service := NewService(memory, nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), SetupInput{Username: "owner", DisplayName: "Owner", Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	current, err := service.Login(context.Background(), LoginInput{Username: owner.Username, Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	delayedStore := &delayedAuthSessionStore{Store: memory, started: make(chan struct{}), release: make(chan struct{})}
	delayedService := NewService(delayedStore, nil, nil, false)
	loginResult := make(chan error, 1)
	go func() {
		_, err := delayedService.Login(context.Background(), LoginInput{Username: owner.Username, Password: testOwnerPassword})
		loginResult <- err
	}()
	<-delayedStore.started
	ownerCtx := identity.WithPrincipal(context.Background(), current.Principal)
	if _, _, err := service.ChangeOwnPassword(ownerCtx, ChangePasswordInput{CurrentPassword: testOwnerPassword, NewPassword: "Changed-owner-password-43!"}); err != nil {
		t.Fatal(err)
	}
	close(delayedStore.release)
	if err := <-loginResult; err == nil {
		t.Fatal("a login validated against the old password revision created a session after the password change")
	}
}

func TestAPIClientLeastPrivilegeAndIntegrationIdempotency(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), SetupInput{Username: "owner", DisplayName: "Owner", Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), principalForUser(owner, "owner-session"))
	operator, err := service.CreateUser(ownerCtx, CreateUserInput{
		Username: "operator", DisplayName: "Operator", Password: "Operator-pass-42!", RoleID: domain.RoleOperator,
	})
	if err != nil {
		t.Fatal(err)
	}
	operatorCtx := identity.WithPrincipal(context.Background(), principalForUser(operator, "operator-session"))
	if _, err := service.CreateAPIClient(operatorCtx, APIClientInput{Name: "too-powerful", Permissions: []string{domain.PermissionUsersManage}}); err == nil {
		t.Fatal("operator delegated a permission it does not own")
	}
	for _, permission := range []string{
		domain.PermissionUsersRead,
		domain.PermissionAuditsRead,
		domain.PermissionBackupsRead,
		domain.PermissionSettingsRead,
	} {
		if _, err := service.CreateAPIClient(ownerCtx, APIClientInput{Name: "unusable-scope", Permissions: []string{permission}}); err == nil {
			t.Fatalf("user-only API client permission %q was delegated", permission)
		}
	}
	secret, err := service.CreateAPIClient(ownerCtx, APIClientInput{Name: "connector", Permissions: []string{domain.PermissionIntegrationsPush}})
	if err != nil {
		t.Fatal(err)
	}
	if secret.OneTimeSecret == "" || secret.Client.TokenPrefix == "" {
		t.Fatalf("unsafe or missing API client response: %+v", secret)
	}
	encoded, err := json.Marshal(secret)
	if err != nil || strings.Contains(string(encoded), "tokenHash") {
		t.Fatalf("API client hash leaked in JSON: %s err=%v", encoded, err)
	}
	clientPrincipal, err := service.Authenticate(context.Background(), secret.OneTimeSecret)
	if err != nil || clientPrincipal.Type != "api_client" || !clientPrincipal.HasPermission(domain.PermissionIntegrationsPush) {
		t.Fatalf("unexpected client principal: %+v err=%v", clientPrincipal, err)
	}
	clientCtx := identity.WithPrincipal(context.Background(), clientPrincipal)
	events := []domain.IntegrationEvent{{
		IdempotencyKey: "delivery-1", Type: "connector.health", OccurredAt: time.Now().UTC(),
		Severity: "info", Title: "Connector healthy", Attributes: map[string]any{"region": "local"},
	}}
	first, err := service.PublishIntegrationEvents(clientCtx, events)
	if err != nil || first.Accepted != 1 || first.Duplicates != 0 {
		t.Fatalf("first publish=%+v err=%v", first, err)
	}
	second, err := service.PublishIntegrationEvents(clientCtx, events)
	if err != nil || second.Accepted != 0 || second.Duplicates != 1 {
		t.Fatalf("duplicate publish=%+v err=%v", second, err)
	}
	audits, err := service.ListSecurityAudits(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	acceptedAudit, duplicateAudit := false, false
	for _, audit := range audits {
		if audit.Action != "integrations.publish" {
			continue
		}
		accepted, _ := audit.Details["accepted"].(int)
		duplicates, _ := audit.Details["duplicates"].(int)
		acceptedAudit = acceptedAudit || accepted == 1 && duplicates == 0
		duplicateAudit = duplicateAudit || accepted == 0 && duplicates == 1
	}
	if !acceptedAudit || !duplicateAudit {
		t.Fatalf("integration audit details were not preserved: accepted=%t duplicate=%t", acceptedAudit, duplicateAudit)
	}
}

func TestAPIClientRotationInvalidatesOldTokenAndUsesCAS(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), SetupInput{Username: "owner", DisplayName: "Owner", Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), principalForUser(owner, "owner-session"))
	secret, err := service.CreateAPIClient(ownerCtx, APIClientInput{Name: "connector", Permissions: []string{domain.PermissionIntegrationsPush}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(context.Background(), secret.OneTimeSecret); err != nil {
		t.Fatal(err)
	}
	enabled := true
	updated, err := service.UpdateAPIClient(ownerCtx, secret.Client.ID, APIClientInput{
		Name: "renamed connector", Permissions: secret.Client.Permissions, Enabled: &enabled, Revision: secret.Client.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(context.Background(), secret.OneTimeSecret); err != nil {
		t.Fatalf("ordinary API client update changed its token: %v", err)
	}
	rotated, err := service.RotateAPIClient(ownerCtx, updated.ID, RotateAPIClientInput{Revision: updated.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if rotated.OneTimeSecret == "" || rotated.OneTimeSecret == secret.OneTimeSecret || rotated.Client.TokenPrefix == secret.Client.TokenPrefix || rotated.Client.Revision != updated.Revision+1 || rotated.Client.LastUsedAt != nil {
		t.Fatalf("unexpected rotation result: %+v", rotated)
	}
	if _, err := service.Authenticate(context.Background(), secret.OneTimeSecret); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old API client token survived rotation: %v", err)
	}
	if principal, err := service.Authenticate(context.Background(), rotated.OneTimeSecret); err != nil || principal.ID != updated.ID {
		t.Fatalf("new API client token is unusable: principal=%+v err=%v", principal, err)
	}
	stale, err := service.RotateAPIClient(ownerCtx, updated.ID, RotateAPIClientInput{Revision: updated.Revision})
	if !errors.Is(err, store.ErrConflict) || stale.OneTimeSecret != "" {
		t.Fatalf("stale rotation returned secret=%q err=%v", stale.OneTimeSecret, err)
	}

	type rotationOutcome struct {
		result APIClientSecret
		err    error
	}
	start := make(chan struct{})
	outcomes := make(chan rotationOutcome, 2)
	for range 2 {
		go func() {
			<-start
			result, rotateErr := service.RotateAPIClient(ownerCtx, updated.ID, RotateAPIClientInput{Revision: rotated.Client.Revision})
			outcomes <- rotationOutcome{result: result, err: rotateErr}
		}()
	}
	close(start)
	var winner APIClientSecret
	successes, conflicts := 0, 0
	for range 2 {
		outcome := <-outcomes
		result, rotateErr := outcome.result, outcome.err
		switch {
		case rotateErr == nil:
			successes++
			winner = result
		case errors.Is(rotateErr, store.ErrConflict):
			conflicts++
			if result.OneTimeSecret != "" {
				t.Fatal("conflicting rotation exposed a one-time secret")
			}
		default:
			t.Fatalf("unexpected concurrent rotation error: %v", rotateErr)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("rotation CAS results: successes=%d conflicts=%d", successes, conflicts)
	}
	if _, err := service.Authenticate(context.Background(), rotated.OneTimeSecret); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("superseded token survived concurrent rotation: %v", err)
	}
	if _, err := service.Authenticate(context.Background(), winner.OneTimeSecret); err != nil {
		t.Fatalf("winning rotated token is unusable: %v", err)
	}
	audits, err := service.ListSecurityAudits(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	rotations := 0
	for _, audit := range audits {
		if audit.Action == "api_clients.rotate" && audit.TargetID == updated.ID {
			rotations++
			encoded, marshalErr := json.Marshal(audit)
			if marshalErr != nil || strings.Contains(string(encoded), winner.OneTimeSecret) || strings.Contains(string(encoded), rotated.OneTimeSecret) {
				t.Fatalf("rotation audit leaked a token: %s err=%v", encoded, marshalErr)
			}
		}
	}
	if rotations != 2 {
		t.Fatalf("rotation audit count=%d, want 2", rotations)
	}
}

func TestAPIClientRotationRequiresManagingUser(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	owner, err := service.SetupOwner(context.Background(), SetupInput{Username: "owner", DisplayName: "Owner", Password: testOwnerPassword})
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), principalForUser(owner, "owner-session"))
	secret, err := service.CreateAPIClient(ownerCtx, APIClientInput{Name: "connector", Permissions: []string{domain.PermissionIntegrationsPush}})
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := service.CreateUser(ownerCtx, CreateUserInput{Username: "viewer", DisplayName: "Viewer", Password: "Viewer-password-42!", RoleID: domain.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	viewerCtx := identity.WithPrincipal(context.Background(), principalForUser(viewer, "viewer-session"))
	if result, err := service.RotateAPIClient(viewerCtx, secret.Client.ID, RotateAPIClientInput{Revision: secret.Client.Revision}); err == nil || result.OneTimeSecret != "" {
		t.Fatalf("viewer rotated API client: result=%+v err=%v", result, err)
	}
	clientPrincipal, err := service.Authenticate(context.Background(), secret.OneTimeSecret)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := service.RotateAPIClient(identity.WithPrincipal(context.Background(), clientPrincipal), secret.Client.ID, RotateAPIClientInput{Revision: secret.Client.Revision}); err == nil || result.OneTimeSecret != "" {
		t.Fatalf("API client principal rotated itself: result=%+v err=%v", result, err)
	}
}

func TestPublishIntegrationEventsRejectsBoundaryWhitespace(t *testing.T) {
	clientCtx := identity.WithPrincipal(context.Background(), domain.Principal{Type: "api_client", ID: "connector-1", Name: "connector"})
	base := domain.IntegrationEvent{
		IdempotencyKey: "delivery-1", Type: "connector.health", OccurredAt: time.Now().UTC(),
		Severity: "info", Title: "Connector healthy", Attributes: map[string]any{},
	}
	tests := []struct {
		name   string
		mutate func(*domain.IntegrationEvent)
	}{
		{name: "idempotency key", mutate: func(event *domain.IntegrationEvent) { event.IdempotencyKey = " delivery-1" }},
		{name: "type", mutate: func(event *domain.IntegrationEvent) { event.Type = "connector.health " }},
		{name: "title", mutate: func(event *domain.IntegrationEvent) { event.Title = " Connector healthy" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := NewService(store.NewMemory(), nil, nil, false)
			event := base
			test.mutate(&event)
			if _, err := service.PublishIntegrationEvents(clientCtx, []domain.IntegrationEvent{event}); err == nil {
				t.Fatal("boundary whitespace was accepted")
			}
			result, err := service.PublishIntegrationEvents(clientCtx, []domain.IntegrationEvent{base})
			if err != nil || result.Accepted != 1 {
				t.Fatalf("invalid request left an integration event behind: result=%+v err=%v", result, err)
			}
		})
	}
}

func TestPublishIntegrationEventsPreservesSummaryAndEnforcesUTF8ByteLimit(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	clientCtx := identity.WithPrincipal(context.Background(), domain.Principal{Type: "api_client", ID: "connector-1", Name: "connector"})
	summary := "  scheduling paused\n  "
	events := []domain.IntegrationEvent{{
		IdempotencyKey: "summary-preserved", Type: "connector.health", OccurredAt: time.Now().UTC(),
		Severity: "info", Title: "Connector state", Summary: summary, Attributes: map[string]any{},
	}}
	result, err := service.PublishIntegrationEvents(clientCtx, events)
	if err != nil || result.Accepted != 1 || events[0].Summary != summary {
		t.Fatalf("summary was rejected or rewritten: result=%+v summary=%q err=%v", result, events[0].Summary, err)
	}

	for name, value := range map[string]string{
		"blank bytes": strings.Repeat(" ", 2001),
		"UTF-8 bytes": strings.Repeat("界", 667),
	} {
		t.Run(name, func(t *testing.T) {
			overLimit := []domain.IntegrationEvent{{
				IdempotencyKey: "summary-over-limit", Type: "connector.health", OccurredAt: time.Now().UTC(),
				Severity: "info", Title: "Connector state", Summary: value, Attributes: map[string]any{},
			}}
			if _, err := service.PublishIntegrationEvents(clientCtx, overLimit); err == nil {
				t.Fatalf("%d-byte summary was accepted", len(value))
			}
		})
	}
}

func TestRunRetentionRecordsMaintenanceHistory(t *testing.T) {
	service := NewService(store.NewMemory(), nil, nil, false)
	result, err := service.RunRetention(context.Background())
	if err != nil || result.Skipped {
		t.Fatalf("retention=%+v err=%v", result, err)
	}
	runs, err := service.ListMaintenanceRuns(context.Background(), 10)
	if err != nil || len(runs) != 1 || runs[0].Type != "retention" || runs[0].Status != "succeeded" || runs[0].FinishedAt == nil {
		t.Fatalf("maintenance runs=%+v err=%v", runs, err)
	}
}

func TestIntegrationAndRetentionMutationsUseAtomicAuditStoreMethods(t *testing.T) {
	memory := store.NewMemory()
	guarded := &standaloneAuditRejectingStore{Store: memory}
	service := NewService(guarded, nil, nil, false)
	now := time.Now().UTC()
	clientCtx := identity.WithPrincipal(context.Background(), domain.Principal{
		Type: "api_client", ID: "connector-1", Name: "connector",
		Permissions: []string{domain.PermissionIntegrationsPush},
	})
	result, err := service.PublishIntegrationEvents(clientCtx, []domain.IntegrationEvent{{
		IdempotencyKey: "delivery-atomic-1", Type: "connector.health", OccurredAt: now,
		Severity: "info", Title: "Healthy", Attributes: map[string]any{},
	}})
	if err != nil || result.Accepted != 1 {
		t.Fatalf("publish=%+v err=%v", result, err)
	}
	policy, err := memory.GetDataRetentionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ownerCtx := identity.WithPrincipal(context.Background(), domain.Principal{Type: "user", ID: "owner-1", Name: "owner", RoleID: domain.RoleOwner})
	policy.Enabled = !policy.Enabled
	if _, err := service.UpdateRetentionPolicy(ownerCtx, policy); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RunRetention(ownerCtx); err != nil {
		t.Fatal(err)
	}
	if guarded.calls != 0 {
		t.Fatalf("mutations made %d standalone audit writes", guarded.calls)
	}
	audits, err := memory.ListSecurityAudits(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{"integrations.publish": false, "retention.update": false, "retention.run": false}
	for _, audit := range audits {
		if _, ok := wanted[audit.Action]; ok {
			wanted[audit.Action] = true
		}
	}
	for action, found := range wanted {
		if !found {
			t.Fatalf("missing atomic security audit %q", action)
		}
	}
}

func TestRunRetentionMarksUnknownTransactionOutcome(t *testing.T) {
	memory := store.NewMemory()
	service := NewService(&outcomeUnknownRetentionStore{Store: memory}, nil, nil, false)
	if _, err := service.RunRetention(context.Background()); !errors.Is(err, store.ErrOutcomeUnknown) {
		t.Fatalf("unexpected retention error: %v", err)
	}
	runs, err := memory.ListMaintenanceRuns(context.Background(), 10)
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" || runs[0].ErrorCode != "transaction_outcome_unknown" {
		t.Fatalf("maintenance runs=%+v err=%v", runs, err)
	}
}
