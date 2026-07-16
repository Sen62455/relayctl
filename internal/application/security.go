package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	passwordauth "github.com/Sen62455/relayctl/internal/auth"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/store"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$`)

const dummyPasswordHash = "$argon2id$v=19$m=32768,t=3,p=1$MDEyMzQ1Njc4OWFiY2RlZg$MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY"

type LoginInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type SetupInput struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
}

type CreateUserInput struct {
	Username           string `json:"username"`
	DisplayName        string `json:"displayName"`
	Password           string `json:"password"`
	RoleID             string `json:"roleId"`
	MustChangePassword bool   `json:"mustChangePassword"`
}

type UpdateUserInput struct {
	DisplayName        string `json:"displayName"`
	RoleID             string `json:"roleId"`
	Enabled            bool   `json:"enabled"`
	MustChangePassword bool   `json:"mustChangePassword"`
	Revision           int64  `json:"revision"`
}

type ChangePasswordInput struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

type ResetPasswordInput struct {
	Password           string `json:"password"`
	MustChangePassword bool   `json:"mustChangePassword"`
	Revision           int64  `json:"revision"`
}

type APIClientInput struct {
	Name        string     `json:"name"`
	Permissions []string   `json:"permissions"`
	Enabled     *bool      `json:"enabled,omitempty"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	Revision    int64      `json:"revision,omitempty"`
}

type RotateAPIClientInput struct {
	Revision int64 `json:"revision"`
}

type APIClientSecret struct {
	Client        domain.APIClient `json:"client"`
	OneTimeSecret string           `json:"oneTimeSecret"`
}

type LoginResult struct {
	Principal domain.Principal `json:"principal"`
	Token     string           `json:"-"`
	ExpiresAt time.Time        `json:"expiresAt"`
}

type AuthStatus struct {
	SetupRequired bool              `json:"setupRequired"`
	Authenticated bool              `json:"authenticated"`
	Principal     *domain.Principal `json:"principal,omitempty"`
}

func (s *Service) ConfigureSessions(ttl, idleTTL time.Duration) error {
	if ttl < time.Hour || ttl > 90*24*time.Hour || idleTTL < 15*time.Minute || idleTTL > ttl {
		return errors.New("session duration is outside the supported range")
	}
	s.sessionTTL, s.sessionIdleTTL = ttl, idleTTL
	return nil
}

func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	count, err := s.store.CountUsers(ctx)
	return count == 0, err
}

func (s *Service) AuthStatus(ctx context.Context, principal *domain.Principal) (AuthStatus, error) {
	required, err := s.SetupRequired(ctx)
	if err != nil {
		return AuthStatus{}, err
	}
	status := AuthStatus{SetupRequired: required, Authenticated: principal != nil}
	if principal != nil {
		copy := *principal
		copy.Permissions = append([]string(nil), principal.Permissions...)
		status.Principal = &copy
	}
	return status, nil
}

func (s *Service) SetupOwner(ctx context.Context, input SetupInput) (domain.User, error) {
	required, err := s.SetupRequired(ctx)
	if err != nil {
		return domain.User{}, err
	}
	if !required {
		return domain.User{}, fmt.Errorf("%w: setup is already complete", store.ErrConflict)
	}
	return s.createUser(ctx, CreateUserInput{
		Username: input.Username, DisplayName: input.DisplayName, Password: input.Password,
		RoleID: domain.RoleOwner, MustChangePassword: false,
	}, "", true)
}

func (s *Service) EnsureBootstrapOwner(ctx context.Context, username, password string) error {
	username, password = strings.TrimSpace(username), strings.TrimSpace(password)
	required, err := s.SetupRequired(ctx)
	if err != nil || !required {
		return err
	}
	if username == "" && password == "" {
		return nil
	}
	if username == "" || password == "" {
		return errors.New("both bootstrap administrator username and password are required")
	}
	_, err = s.SetupOwner(ctx, SetupInput{Username: username, DisplayName: "RelayCtl Owner", Password: password})
	return err
}

func (s *Service) Login(ctx context.Context, input LoginInput) (LoginResult, error) {
	username := strings.TrimSpace(input.Username)
	if len(username) > 64 || len(input.Password) > 128 {
		return LoginResult{}, errors.New("invalid username or password")
	}
	user, err := s.store.GetUserByUsername(ctx, username)
	if err != nil {
		_, _ = passwordauth.VerifyPassword(dummyPasswordHash, input.Password)
		if auditErr := s.recordAuthAudit(ctx, domain.SecurityAuditEvent{ActorType: "anonymous", ActorName: "anonymous", Action: "auth.login", Outcome: "failed", Details: map[string]any{"reason": "invalid_credentials"}}); auditErr != nil {
			return LoginResult{}, auditErr
		}
		return LoginResult{}, errors.New("invalid username or password")
	}
	valid, verifyErr := passwordauth.VerifyPassword(user.PasswordHash, input.Password)
	if verifyErr != nil || !valid || !user.Enabled {
		if auditErr := s.recordAuthAudit(ctx, domain.SecurityAuditEvent{ActorType: "user", ActorID: user.ID, ActorName: user.Username, Action: "auth.login", TargetType: "user", TargetID: user.ID, Outcome: "failed", Details: map[string]any{"reason": "invalid_credentials"}}); auditErr != nil {
			return LoginResult{}, auditErr
		}
		return LoginResult{}, errors.New("invalid username or password")
	}
	return s.createUserSession(ctx, user, "auth.login")
}

func (s *Service) Authenticate(ctx context.Context, token string) (domain.Principal, error) {
	token = strings.TrimSpace(token)
	if len(token) < 24 || len(token) > 160 {
		return domain.Principal{}, store.ErrNotFound
	}
	hash := sha256.Sum256([]byte(token))
	now := s.now()
	if strings.HasPrefix(token, "rctl_s_") {
		session, user, err := s.store.GetAuthSessionByTokenHash(ctx, hash[:], now)
		if err != nil {
			return domain.Principal{}, err
		}
		_ = s.store.TouchAuthSession(ctx, session.ID, now, now.Add(s.sessionIdleTTL))
		return principalForUser(user, session.ID), nil
	}
	if strings.HasPrefix(token, "rctl_") {
		client, err := s.store.GetAPIClientByTokenHash(ctx, hash[:], now)
		if err != nil {
			return domain.Principal{}, err
		}
		_ = s.store.TouchAPIClient(ctx, client.ID, now)
		return domain.Principal{Type: "api_client", ID: client.ID, Name: client.Name,
			DisplayName: client.Name, Permissions: append([]string(nil), client.Permissions...)}, nil
	}
	return domain.Principal{}, store.ErrNotFound
}

func (s *Service) Logout(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	principal, _ := identity.PrincipalFromContext(ctx)
	now := s.now()
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "auth.logout", "session", sessionID, "succeeded", nil), now)
	return s.store.RevokeAuthSessionWithAudit(ctx, sessionID, now, audit)
}

func (s *Service) ListRoles(ctx context.Context) ([]domain.Role, error) {
	return s.store.ListRoles(ctx)
}
func (s *Service) ListUsers(ctx context.Context) ([]domain.User, error) {
	return s.store.ListUsers(ctx)
}

func (s *Service) CreateUser(ctx context.Context, input CreateUserInput) (domain.User, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return domain.User{}, errors.New("authenticated user session is required")
	}
	if input.RoleID == domain.RoleOwner && principal.RoleID != domain.RoleOwner {
		return domain.User{}, errors.New("only an owner can create another owner")
	}
	return s.createUser(ctx, input, principal.ID, false)
}

func (s *Service) createUser(ctx context.Context, input CreateUserInput, createdBy string, initialOwner bool) (domain.User, error) {
	input.Username = strings.TrimSpace(input.Username)
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	input.RoleID = strings.TrimSpace(input.RoleID)
	if !usernamePattern.MatchString(input.Username) || len(input.DisplayName) < 1 || len(input.DisplayName) > 120 {
		return domain.User{}, errors.New("user name or display name is invalid")
	}
	roles, err := s.store.ListRoles(ctx)
	if err != nil {
		return domain.User{}, err
	}
	if !roleExists(roles, input.RoleID) {
		return domain.User{}, errors.New("role is invalid")
	}
	hash, err := passwordauth.HashPassword(input.Password)
	if err != nil {
		return domain.User{}, err
	}
	now := s.now()
	userInput := domain.User{ID: newID(), Username: input.Username,
		DisplayName: input.DisplayName, PasswordHash: hash, RoleID: input.RoleID, Enabled: true,
		MustChangePassword: input.MustChangePassword, Revision: 1, CreatedBy: createdBy,
		CreatedAt: now, UpdatedAt: now}
	var user domain.User
	principal, _ := identity.PrincipalFromContext(ctx)
	if principal.Type == "" {
		principal = domain.Principal{Type: "system", Name: "bootstrap"}
	}
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "users.create", "user", userInput.ID, "succeeded", map[string]any{"roleId": userInput.RoleID}), now)
	if initialOwner {
		user, err = s.store.CreateInitialOwnerWithAudit(ctx, userInput, audit)
	} else {
		user, err = s.store.CreateUserWithAudit(ctx, userInput, audit)
	}
	return user, err
}

func (s *Service) UpdateUser(ctx context.Context, id string, input UpdateUserInput) (domain.User, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return domain.User{}, errors.New("authenticated user session is required")
	}
	current, err := s.store.GetUser(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.User{}, err
	}
	input.DisplayName, input.RoleID = strings.TrimSpace(input.DisplayName), strings.TrimSpace(input.RoleID)
	if len(input.DisplayName) < 1 || len(input.DisplayName) > 120 || input.Revision != current.Revision {
		return domain.User{}, errors.New("user update is invalid or stale")
	}
	roles, err := s.store.ListRoles(ctx)
	if err != nil {
		return domain.User{}, err
	}
	if !roleExists(roles, input.RoleID) {
		return domain.User{}, errors.New("role is invalid")
	}
	if (current.RoleID == domain.RoleOwner || input.RoleID == domain.RoleOwner) && principal.RoleID != domain.RoleOwner {
		return domain.User{}, errors.New("only an owner can modify owner accounts")
	}
	if principal.ID == current.ID && (!input.Enabled || input.RoleID != current.RoleID) {
		return domain.User{}, errors.New("you cannot disable or change your own role")
	}
	if current.RoleID == domain.RoleOwner && (!input.Enabled || input.RoleID != domain.RoleOwner) {
		users, err := s.store.ListUsers(ctx)
		if err != nil {
			return domain.User{}, err
		}
		if countEnabledOwners(users) <= 1 {
			return domain.User{}, errors.New("the last enabled owner cannot be removed")
		}
	}
	current.DisplayName, current.RoleID, current.Enabled, current.MustChangePassword, current.UpdatedAt = input.DisplayName, input.RoleID, input.Enabled, input.MustChangePassword, s.now()
	audit := s.prepareAuthAudit(auditForPrincipal(principal, "users.update", "user", current.ID, "succeeded", map[string]any{"roleId": current.RoleID, "enabled": current.Enabled}))
	updated, err := s.store.UpdateUserWithAudit(ctx, current, !current.Enabled, audit)
	if err != nil {
		return domain.User{}, err
	}
	return updated, nil
}

func (s *Service) ResetUserPassword(ctx context.Context, id string, input ResetPasswordInput) (domain.User, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return domain.User{}, errors.New("authenticated user session is required")
	}
	current, err := s.store.GetUser(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.User{}, err
	}
	if current.RoleID == domain.RoleOwner && principal.RoleID != domain.RoleOwner {
		return domain.User{}, errors.New("only an owner can reset an owner password")
	}
	hash, err := passwordauth.HashPassword(input.Password)
	if err != nil {
		return domain.User{}, err
	}
	now := s.now()
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "users.reset_password", "user", current.ID, "succeeded", nil), now)
	updated, err := s.store.UpdateUserPasswordWithAudit(ctx, current.ID, hash, input.MustChangePassword, input.Revision, "", now, audit)
	if err != nil {
		return domain.User{}, err
	}
	return updated, nil
}

func (s *Service) ChangeOwnPassword(ctx context.Context, input ChangePasswordInput) (domain.User, LoginResult, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return domain.User{}, LoginResult{}, errors.New("user session is required")
	}
	user, err := s.store.GetUser(ctx, principal.ID)
	if err != nil {
		return domain.User{}, LoginResult{}, err
	}
	valid, err := passwordauth.VerifyPassword(user.PasswordHash, input.CurrentPassword)
	if err != nil || !valid {
		return domain.User{}, LoginResult{}, errors.New("current password is incorrect")
	}
	hash, err := passwordauth.HashPassword(input.NewPassword)
	if err != nil {
		return domain.User{}, LoginResult{}, err
	}
	now := s.now()
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "auth.change_password", "user", user.ID, "succeeded", nil), now)
	updated, err := s.store.UpdateUserPasswordWithAudit(ctx, user.ID, hash, false, user.Revision, "", now, audit)
	if err != nil {
		return domain.User{}, LoginResult{}, err
	}
	rotated, err := s.createUserSession(ctx, updated, "auth.session_rotated")
	if err != nil {
		return updated, LoginResult{}, err
	}
	return updated, rotated, nil
}

func (s *Service) ListAPIClients(ctx context.Context) ([]domain.APIClient, error) {
	return s.store.ListAPIClients(ctx)
}

func (s *Service) CreateAPIClient(ctx context.Context, input APIClientInput) (APIClientSecret, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return APIClientSecret{}, errors.New("authenticated user session is required")
	}
	name := strings.TrimSpace(input.Name)
	if len(name) < 1 || len(name) > 120 {
		return APIClientSecret{}, errors.New("API client name is invalid")
	}
	permissions, err := validateClientPermissions(principal, input.Permissions)
	if err != nil {
		return APIClientSecret{}, err
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	now := s.now()
	if input.ExpiresAt != nil {
		value := input.ExpiresAt.UTC()
		if !value.After(now) || value.After(now.AddDate(5, 0, 0)) {
			return APIClientSecret{}, errors.New("API client expiry is invalid")
		}
		input.ExpiresAt = &value
	}
	token, hash, err := newAuthToken("rctl_")
	if err != nil {
		return APIClientSecret{}, err
	}
	prefix := token[:min(len(token), 17)]
	clientInput := domain.APIClient{ID: newID(), Name: name, TokenPrefix: prefix, TokenHash: hash, Permissions: permissions, Enabled: enabled, ExpiresAt: input.ExpiresAt, Revision: 1, CreatedBy: principal.ID, CreatedAt: now, UpdatedAt: now}
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "api_clients.create", "api_client", clientInput.ID, "succeeded", map[string]any{"permissions": permissions}), now)
	client, err := s.store.CreateAPIClientWithAudit(ctx, clientInput, audit)
	if err != nil {
		return APIClientSecret{}, err
	}
	return APIClientSecret{Client: client, OneTimeSecret: token}, nil
}

func (s *Service) UpdateAPIClient(ctx context.Context, id string, input APIClientInput) (domain.APIClient, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return domain.APIClient{}, errors.New("authenticated user session is required")
	}
	clients, err := s.store.ListAPIClients(ctx)
	if err != nil {
		return domain.APIClient{}, err
	}
	var current *domain.APIClient
	for index := range clients {
		if clients[index].ID == strings.TrimSpace(id) {
			current = &clients[index]
			break
		}
	}
	if current == nil {
		return domain.APIClient{}, store.ErrNotFound
	}
	if input.Revision != current.Revision {
		return domain.APIClient{}, fmt.Errorf("%w: API client revision", store.ErrConflict)
	}
	name := strings.TrimSpace(input.Name)
	if len(name) < 1 || len(name) > 120 {
		return domain.APIClient{}, errors.New("API client name is invalid")
	}
	permissions, err := validateClientPermissions(principal, input.Permissions)
	if err != nil {
		return domain.APIClient{}, err
	}
	enabled := current.Enabled
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	current.Name, current.Enabled, current.Permissions, current.ExpiresAt, current.UpdatedAt = name, enabled, permissions, input.ExpiresAt, s.now()
	audit := s.prepareAuthAudit(auditForPrincipal(principal, "api_clients.update", "api_client", current.ID, "succeeded", map[string]any{"enabled": current.Enabled, "permissions": permissions}))
	updated, err := s.store.UpdateAPIClientWithAudit(ctx, *current, audit)
	return updated, err
}

func (s *Service) RotateAPIClient(ctx context.Context, id string, input RotateAPIClientInput) (APIClientSecret, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "user" {
		return APIClientSecret{}, errors.New("authenticated user session is required")
	}
	if !principal.HasPermission(domain.PermissionAPIClientsManage) {
		return APIClientSecret{}, errors.New("API client management permission is required")
	}
	if input.Revision < 1 {
		return APIClientSecret{}, errors.New("API client revision is invalid")
	}
	clients, err := s.store.ListAPIClients(ctx)
	if err != nil {
		return APIClientSecret{}, err
	}
	var current *domain.APIClient
	for index := range clients {
		if clients[index].ID == strings.TrimSpace(id) {
			current = &clients[index]
			break
		}
	}
	if current == nil {
		return APIClientSecret{}, store.ErrNotFound
	}
	if input.Revision != current.Revision {
		return APIClientSecret{}, fmt.Errorf("%w: API client revision", store.ErrConflict)
	}
	token, hash, err := newAuthToken("rctl_")
	if err != nil {
		return APIClientSecret{}, err
	}
	now := s.now()
	current.TokenHash = hash
	current.TokenPrefix = token[:min(len(token), 17)]
	current.LastUsedAt = nil
	current.UpdatedAt = now
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "api_clients.rotate", "api_client", current.ID, "succeeded", map[string]any{"tokenPrefix": current.TokenPrefix}), now)
	rotated, err := s.store.RotateAPIClientWithAudit(ctx, *current, audit)
	if err != nil {
		return APIClientSecret{}, err
	}
	return APIClientSecret{Client: rotated, OneTimeSecret: token}, nil
}

func (s *Service) ListSecurityAudits(ctx context.Context, limit int) ([]domain.SecurityAuditEvent, error) {
	return s.store.ListSecurityAudits(ctx, limit)
}

func (s *Service) RecordSecurityAudit(ctx context.Context, event domain.SecurityAuditEvent) error {
	return s.recordAuthAudit(ctx, event)
}

func (s *Service) PublishIntegrationEvents(ctx context.Context, events []domain.IntegrationEvent) (domain.IntegrationPublishResult, error) {
	principal, ok := identity.PrincipalFromContext(ctx)
	if !ok || principal.Type != "api_client" {
		return domain.IntegrationPublishResult{}, errors.New("API client authentication is required")
	}
	if len(events) < 1 || len(events) > 100 {
		return domain.IntegrationPublishResult{}, errors.New("events must contain between 1 and 100 entries")
	}
	seen := make(map[string]bool, len(events))
	now := s.now()
	for index := range events {
		event := &events[index]
		idempotencyKey := strings.TrimSpace(event.IdempotencyKey)
		eventType := strings.TrimSpace(event.Type)
		title := strings.TrimSpace(event.Title)
		if event.IdempotencyKey != idempotencyKey || event.Type != eventType || event.Title != title || len(event.IdempotencyKey) < 1 || len(event.IdempotencyKey) > 128 || seen[event.IdempotencyKey] || len(event.Type) < 1 || len(event.Type) > 100 || event.OccurredAt.IsZero() || !oneOfString(event.Severity, "info", "warning", "critical") || len(event.Title) < 1 || len(event.Title) > 200 || !utf8.ValidString(event.Summary) || len(event.Summary) > 2000 {
			return domain.IntegrationPublishResult{}, fmt.Errorf("event %d is invalid", index)
		}
		seen[event.IdempotencyKey] = true
		if event.Attributes == nil {
			event.Attributes = map[string]any{}
		}
		encoded, err := json.Marshal(event.Attributes)
		if err != nil || len(encoded) > 16*1024 {
			return domain.IntegrationPublishResult{}, fmt.Errorf("event %d attributes are invalid or too large", index)
		}
		event.ID = newID()
		event.APIClientID = principal.ID
		event.OccurredAt = event.OccurredAt.UTC()
	}
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "integrations.publish", "integration_events", "batch", "succeeded", nil), now)
	return s.store.PublishIntegrationEventsWithAudit(ctx, principal.ID, events, now, audit)
}

func (s *Service) OperationsOverview(ctx context.Context) (domain.OperationsOverview, error) {
	result := domain.OperationsOverview{GeneratedAt: s.now()}
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error { var err error; result.Users, err = s.store.ListUsers(groupCtx); return err })
	group.Go(func() error { var err error; result.Roles, err = s.store.ListRoles(groupCtx); return err })
	group.Go(func() error { var err error; result.APIClients, err = s.store.ListAPIClients(groupCtx); return err })
	group.Go(func() error {
		var err error
		result.AuditEvents, err = s.store.ListSecurityAudits(groupCtx, 100)
		return err
	})
	group.Go(func() error {
		var err error
		result.RetentionPolicy, err = s.store.GetDataRetentionPolicy(groupCtx)
		return err
	})
	group.Go(func() error {
		var err error
		result.MaintenanceRuns, err = s.store.ListMaintenanceRuns(groupCtx, 50)
		return err
	})
	if err := group.Wait(); err != nil {
		return domain.OperationsOverview{}, err
	}
	return result, nil
}

func (s *Service) UpdateRetentionPolicy(ctx context.Context, policy domain.DataRetentionPolicy) (domain.DataRetentionPolicy, error) {
	principal, _ := identity.PrincipalFromContext(ctx)
	if policy.RawRequestDays < 7 || policy.RawRequestDays > 365 || policy.RollupDays < policy.RawRequestDays || policy.RollupDays > 3650 || policy.CollectionRunDays < 7 || policy.CollectionRunDays > 730 || policy.ConfigSnapshotDays < 30 || policy.ConfigSnapshotDays > 3650 || policy.SecurityAuditDays < 30 || policy.SecurityAuditDays > 3650 || policy.IntegrationEventDays < 7 || policy.IntegrationEventDays > 3650 {
		return domain.DataRetentionPolicy{}, errors.New("retention policy is invalid")
	}
	policy.UpdatedBy = identity.Actor(ctx)
	now := s.now()
	policy.UpdatedAt = now
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "retention.update", "retention_policy", "global", "succeeded", nil), now)
	return s.store.UpdateDataRetentionPolicyWithAudit(ctx, policy, audit)
}

func (s *Service) RunRetention(ctx context.Context) (domain.RetentionResult, error) {
	principal, _ := identity.PrincipalFromContext(ctx)
	started := s.now()
	run := domain.MaintenanceRun{ID: newID(), Type: "retention", Status: "running", Result: map[string]any{}, StartedAt: started}
	if err := s.store.CreateMaintenanceRun(ctx, run); err != nil {
		return domain.RetentionResult{}, err
	}
	audit := s.prepareAuthAuditAt(auditForPrincipal(principal, "retention.run", "retention_policy", "global", "succeeded", nil), started)
	result, err := s.store.RunDataRetentionWithAudit(ctx, started, audit)
	run.Status = "succeeded"
	if err != nil {
		run.Status = "failed"
		run.ErrorCode = "retention_failed"
		if errors.Is(err, store.ErrOutcomeUnknown) {
			run.ErrorCode = "transaction_outcome_unknown"
		}
	} else if result.Skipped {
		run.Status = "skipped"
	}
	finished := s.now()
	run.FinishedAt = &finished
	run.Result = map[string]any{
		"skipped": result.Skipped, "rollupsWritten": result.RollupsWritten,
		"requestObservationsPurged": result.RequestObservationsPurged, "rollupsPurged": result.RollupsPurged,
		"collectionRunsPurged": result.CollectionRunsPurged, "configSnapshotsPurged": result.ConfigSnapshotsPurged,
		"securityAuditsPurged": result.SecurityAuditsPurged, "integrationEventsPurged": result.IntegrationEventsPurged,
	}
	finalizeCtx, cancelFinalize := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	finalizeErr := s.store.CompleteMaintenanceRun(finalizeCtx, run)
	cancelFinalize()
	if err == nil && finalizeErr != nil {
		return result, finalizeErr
	}
	return result, err
}

func (s *Service) ListMaintenanceRuns(ctx context.Context, limit int) ([]domain.MaintenanceRun, error) {
	return s.store.ListMaintenanceRuns(ctx, limit)
}

func principalForUser(user domain.User, sessionID string) domain.Principal {
	return domain.Principal{Type: "user", ID: user.ID, Name: user.Username, DisplayName: user.DisplayName, RoleID: user.RoleID, Permissions: append([]string(nil), user.Permissions...), MustChangePassword: user.MustChangePassword, SessionID: sessionID}
}

func (s *Service) createUserSession(ctx context.Context, user domain.User, auditAction string) (LoginResult, error) {
	token, tokenHash, err := newAuthToken("rctl_s_")
	if err != nil {
		return LoginResult{}, err
	}
	now := s.now()
	expires := now.Add(s.sessionTTL)
	idleExpires := now.Add(s.sessionIdleTTL)
	if idleExpires.After(expires) {
		idleExpires = expires
	}
	session := domain.AuthSession{ID: newID(), UserID: user.ID, TokenHash: tokenHash,
		CreatedAt: now, LastSeenAt: now, IdleExpiresAt: idleExpires, ExpiresAt: expires}
	audit := s.prepareAuthAuditAt(domain.SecurityAuditEvent{ActorType: "user", ActorID: user.ID, ActorName: user.Username,
		Action: auditAction, TargetType: "session", TargetID: session.ID, Outcome: "succeeded"}, now)
	if err := s.store.CreateAuthSessionWithAudit(ctx, session, user.Revision, audit); err != nil {
		return LoginResult{}, err
	}
	principal := principalForUser(user, session.ID)
	return LoginResult{Principal: principal, Token: token, ExpiresAt: expires}, nil
}
func newAuthToken(prefix string) (string, []byte, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", nil, fmt.Errorf("generate authentication token: %w", err)
	}
	token := prefix + base64.RawURLEncoding.EncodeToString(bytes)
	hash := sha256.Sum256([]byte(token))
	return token, hash[:], nil
}
func roleExists(roles []domain.Role, id string) bool {
	for _, role := range roles {
		if role.ID == id {
			return true
		}
	}
	return false
}
func countEnabledOwners(users []domain.User) int {
	count := 0
	for _, user := range users {
		if user.Enabled && user.RoleID == domain.RoleOwner {
			count++
		}
	}
	return count
}
func validateClientPermissions(principal domain.Principal, values []string) ([]string, error) {
	if len(values) < 1 || len(values) > 32 {
		return nil, errors.New("API client permissions must contain between 1 and 32 entries")
	}
	allowed := make(map[string]bool, len(principal.Permissions))
	for _, value := range principal.Permissions {
		allowed[value] = true
	}
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] || !allowed[value] || !delegableAPIClientPermission(value) {
			return nil, errors.New("API client permission is invalid or exceeds the operator permissions")
		}
		seen[value] = true
		result = append(result, value)
	}
	sort.Strings(result)
	return result, nil
}

func delegableAPIClientPermission(value string) bool {
	switch value {
	case domain.PermissionIntegrationsPush,
		domain.PermissionDashboardRead,
		domain.PermissionInstancesRead,
		domain.PermissionResourcesRead,
		domain.PermissionUsageRead,
		domain.PermissionReliabilityRead,
		domain.PermissionTopologyRead,
		domain.PermissionEventsRead,
		domain.PermissionTenantsRead,
		domain.PermissionGovernanceRead,
		domain.PermissionDiagnosticsRead:
		return true
	default:
		return false
	}
}
func auditForPrincipal(principal domain.Principal, action, targetType, targetID, outcome string, details map[string]any) domain.SecurityAuditEvent {
	actorType := principal.Type
	if actorType == "" {
		actorType = "system"
	}
	actorName := principal.Name
	if actorName == "" {
		actorName = "system"
	}
	return domain.SecurityAuditEvent{ActorType: actorType, ActorID: principal.ID, ActorName: actorName, Action: action, TargetType: targetType, TargetID: targetID, Outcome: outcome, Details: details}
}
func (s *Service) prepareAuthAudit(event domain.SecurityAuditEvent) domain.SecurityAuditEvent {
	return s.prepareAuthAuditAt(event, s.now())
}

func (s *Service) prepareAuthAuditAt(event domain.SecurityAuditEvent, occurredAt time.Time) domain.SecurityAuditEvent {
	event.OccurredAt = occurredAt
	if event.Details == nil {
		event.Details = map[string]any{}
	}
	return event
}

func (s *Service) recordAuthAudit(ctx context.Context, event domain.SecurityAuditEvent) error {
	event = s.prepareAuthAudit(event)
	if err := s.store.RecordSecurityAudit(ctx, event); err != nil {
		slog.ErrorContext(ctx, "security audit persistence failed", "action", event.Action, "outcome", event.Outcome, "error", err)
		return err
	}
	return nil
}
