package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) CountUsers(context.Context) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.users), nil
}

func (m *Memory) ListRoles(context.Context) ([]domain.Role, error) {
	return cloneRoles(memoryRoles()), nil
}

func (m *Memory) ListUsers(context.Context) ([]domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.User, 0, len(m.users))
	roles := roleMap(memoryRoles())
	for _, user := range m.users {
		result = append(result, decorateMemoryUser(user, roles))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Username < result[j].Username })
	return result, nil
}

func (m *Memory) GetUser(_ context.Context, id string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	user, ok := m.users[id]
	if !ok {
		return domain.User{}, ErrNotFound
	}
	return decorateMemoryUser(user, roleMap(memoryRoles())), nil
}

func (m *Memory) GetUserByUsername(_ context.Context, username string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.usernames[strings.ToLower(strings.TrimSpace(username))]
	if !ok {
		return domain.User{}, ErrNotFound
	}
	return decorateMemoryUser(m.users[id], roleMap(memoryRoles())), nil
}

func (m *Memory) CreateInitialOwner(_ context.Context, user domain.User) (domain.User, error) {
	return m.createInitialOwner(user, nil)
}

func (m *Memory) CreateInitialOwnerWithAudit(_ context.Context, user domain.User, audit domain.SecurityAuditEvent) (domain.User, error) {
	return m.createInitialOwner(user, &audit)
}

func (m *Memory) createInitialOwner(user domain.User, audit *domain.SecurityAuditEvent) (domain.User, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.User{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.users) != 0 || user.RoleID != domain.RoleOwner {
		return domain.User{}, ErrConflict
	}
	normalized := strings.ToLower(user.Username)
	if _, exists := m.users[user.ID]; exists || m.usernames[normalized] != "" {
		return domain.User{}, ErrConflict
	}
	m.users[user.ID] = cloneSecurityUser(user)
	m.usernames[normalized] = user.ID
	m.appendSecurityAuditLocked(audit)
	return decorateMemoryUser(user, roleMap(memoryRoles())), nil
}

func (m *Memory) CreateUser(_ context.Context, user domain.User) (domain.User, error) {
	return m.createUser(user, nil)
}

func (m *Memory) CreateUserWithAudit(_ context.Context, user domain.User, audit domain.SecurityAuditEvent) (domain.User, error) {
	return m.createUser(user, &audit)
}

func (m *Memory) createUser(user domain.User, audit *domain.SecurityAuditEvent) (domain.User, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.User{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	normalized := strings.ToLower(user.Username)
	if _, exists := m.users[user.ID]; exists || m.usernames[normalized] != "" {
		return domain.User{}, ErrConflict
	}
	if _, ok := roleMap(memoryRoles())[user.RoleID]; !ok {
		return domain.User{}, ErrConflict
	}
	m.users[user.ID] = cloneSecurityUser(user)
	m.usernames[normalized] = user.ID
	m.appendSecurityAuditLocked(audit)
	return decorateMemoryUser(user, roleMap(memoryRoles())), nil
}

func (m *Memory) UpdateUser(_ context.Context, user domain.User) (domain.User, error) {
	return m.updateUser(user, false, nil)
}

func (m *Memory) UpdateUserWithAudit(_ context.Context, user domain.User, revokeSessions bool, audit domain.SecurityAuditEvent) (domain.User, error) {
	return m.updateUser(user, revokeSessions, &audit)
}

func (m *Memory) updateUser(user domain.User, revokeSessions bool, audit *domain.SecurityAuditEvent) (domain.User, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.User{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.users[user.ID]
	if !ok {
		return domain.User{}, ErrNotFound
	}
	if user.Revision != current.Revision {
		return domain.User{}, ErrConflict
	}
	if _, ok := roleMap(memoryRoles())[user.RoleID]; !ok {
		return domain.User{}, ErrConflict
	}
	if current.Enabled && current.RoleID == domain.RoleOwner && (!user.Enabled || user.RoleID != domain.RoleOwner) {
		enabledOwners := 0
		for _, candidate := range m.users {
			if candidate.Enabled && candidate.RoleID == domain.RoleOwner {
				enabledOwners++
			}
		}
		if enabledOwners <= 1 {
			return domain.User{}, ErrConflict
		}
	}
	current.DisplayName = user.DisplayName
	current.RoleID = user.RoleID
	current.Enabled = user.Enabled
	current.MustChangePassword = user.MustChangePassword
	current.Revision++
	current.UpdatedAt = user.UpdatedAt
	m.users[user.ID] = current
	if revokeSessions {
		m.revokeUserSessionsLocked(user.ID, "", user.UpdatedAt)
	}
	m.appendSecurityAuditLocked(audit)
	return decorateMemoryUser(current, roleMap(memoryRoles())), nil
}

func (m *Memory) UpdateUserPassword(_ context.Context, id, passwordHash string, mustChange bool, revision int64, now time.Time) (domain.User, error) {
	return m.updateUserPassword(id, passwordHash, mustChange, revision, "", now, nil)
}

func (m *Memory) UpdateUserPasswordWithAudit(_ context.Context, id, passwordHash string, mustChange bool, revision int64, exceptSessionID string, now time.Time, audit domain.SecurityAuditEvent) (domain.User, error) {
	return m.updateUserPassword(id, passwordHash, mustChange, revision, exceptSessionID, now, &audit)
}

func (m *Memory) updateUserPassword(id, passwordHash string, mustChange bool, revision int64, exceptSessionID string, now time.Time, audit *domain.SecurityAuditEvent) (domain.User, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.User{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	user, ok := m.users[id]
	if !ok {
		return domain.User{}, ErrNotFound
	}
	if user.Revision != revision {
		return domain.User{}, ErrConflict
	}
	user.PasswordHash = passwordHash
	user.MustChangePassword = mustChange
	user.Revision++
	user.UpdatedAt = now
	m.users[id] = user
	m.revokeUserSessionsLocked(id, exceptSessionID, now)
	m.appendSecurityAuditLocked(audit)
	return decorateMemoryUser(user, roleMap(memoryRoles())), nil
}

func (m *Memory) RecordUserLogin(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	user, ok := m.users[id]
	if !ok {
		return ErrNotFound
	}
	user.LastLoginAt = &now
	m.users[id] = user
	return nil
}

func (m *Memory) CreateAuthSession(_ context.Context, session domain.AuthSession) error {
	return m.createAuthSession(session, 0, nil)
}

func (m *Memory) CreateAuthSessionWithAudit(_ context.Context, session domain.AuthSession, expectedUserRevision int64, audit domain.SecurityAuditEvent) error {
	return m.createAuthSession(session, expectedUserRevision, &audit)
}

func (m *Memory) createAuthSession(session domain.AuthSession, expectedUserRevision int64, audit *domain.SecurityAuditEvent) error {
	if err := validateSecurityAudit(audit); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	user, ok := m.users[session.UserID]
	if !ok || !user.Enabled || expectedUserRevision > 0 && user.Revision != expectedUserRevision {
		return ErrConflict
	}
	key := string(session.TokenHash)
	if _, ok := m.authSessions[key]; ok {
		return ErrConflict
	}
	m.authSessions[key] = session
	value := session.CreatedAt
	user.LastLoginAt = &value
	m.users[session.UserID] = user
	m.appendSecurityAuditLocked(audit)
	return nil
}

func (m *Memory) GetAuthSessionByTokenHash(_ context.Context, hash []byte, now time.Time) (domain.AuthSession, domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	session, ok := m.authSessions[string(hash)]
	if !ok || session.RevokedAt != nil || !now.Before(session.ExpiresAt) || !now.Before(session.IdleExpiresAt) {
		return domain.AuthSession{}, domain.User{}, ErrNotFound
	}
	user, ok := m.users[session.UserID]
	if !ok || !user.Enabled {
		return domain.AuthSession{}, domain.User{}, ErrNotFound
	}
	return session, decorateMemoryUser(user, roleMap(memoryRoles())), nil
}

func (m *Memory) TouchAuthSession(_ context.Context, id string, seenAt, idleExpiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, session := range m.authSessions {
		if session.ID != id {
			continue
		}
		session.LastSeenAt = seenAt
		if idleExpiresAt.After(session.ExpiresAt) {
			idleExpiresAt = session.ExpiresAt
		}
		session.IdleExpiresAt = idleExpiresAt
		m.authSessions[key] = session
		return nil
	}
	return ErrNotFound
}

func (m *Memory) RevokeAuthSession(_ context.Context, id string, now time.Time) error {
	return m.revokeAuthSession(id, now, nil)
}

func (m *Memory) RevokeAuthSessionWithAudit(_ context.Context, id string, now time.Time, audit domain.SecurityAuditEvent) error {
	return m.revokeAuthSession(id, now, &audit)
}

func (m *Memory) revokeAuthSession(id string, now time.Time, audit *domain.SecurityAuditEvent) error {
	if err := validateSecurityAudit(audit); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, session := range m.authSessions {
		if session.ID == id {
			session.RevokedAt = &now
			m.authSessions[key] = session
			m.appendSecurityAuditLocked(audit)
			return nil
		}
	}
	return ErrNotFound
}

func (m *Memory) RevokeUserSessions(_ context.Context, userID, exceptID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokeUserSessionsLocked(userID, exceptID, now)
	return nil
}

func (m *Memory) revokeUserSessionsLocked(userID, exceptID string, now time.Time) {
	for key, session := range m.authSessions {
		if session.UserID == userID && session.ID != exceptID && session.RevokedAt == nil {
			session.RevokedAt = &now
			m.authSessions[key] = session
		}
	}
}

func (m *Memory) DeleteExpiredAuthSessions(_ context.Context, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var count int64
	for key, session := range m.authSessions {
		if session.RevokedAt != nil || !now.Before(session.ExpiresAt) || !now.Before(session.IdleExpiresAt) {
			delete(m.authSessions, key)
			count++
		}
	}
	return count, nil
}

func (m *Memory) ListAPIClients(context.Context) ([]domain.APIClient, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.APIClient, 0, len(m.apiClients))
	for _, client := range m.apiClients {
		result = append(result, cloneAPIClient(client))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (m *Memory) GetAPIClientByTokenHash(_ context.Context, hash []byte, now time.Time) (domain.APIClient, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id := m.apiClientTokens[string(hash)]
	client, ok := m.apiClients[id]
	if !ok || !client.Enabled || client.ExpiresAt != nil && !now.Before(*client.ExpiresAt) {
		return domain.APIClient{}, ErrNotFound
	}
	return cloneAPIClient(client), nil
}

func (m *Memory) CreateAPIClient(_ context.Context, client domain.APIClient) (domain.APIClient, error) {
	return m.createAPIClient(client, nil)
}

func (m *Memory) CreateAPIClientWithAudit(_ context.Context, client domain.APIClient, audit domain.SecurityAuditEvent) (domain.APIClient, error) {
	return m.createAPIClient(client, &audit)
}

func (m *Memory) createAPIClient(client domain.APIClient, audit *domain.SecurityAuditEvent) (domain.APIClient, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.APIClient{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.apiClients[client.ID]; exists || m.apiClientTokens[string(client.TokenHash)] != "" {
		return domain.APIClient{}, ErrConflict
	}
	m.apiClients[client.ID] = cloneAPIClient(client)
	m.apiClientTokens[string(client.TokenHash)] = client.ID
	m.appendSecurityAuditLocked(audit)
	return cloneAPIClient(client), nil
}

func (m *Memory) UpdateAPIClient(_ context.Context, client domain.APIClient) (domain.APIClient, error) {
	return m.updateAPIClient(client, nil)
}

func (m *Memory) UpdateAPIClientWithAudit(_ context.Context, client domain.APIClient, audit domain.SecurityAuditEvent) (domain.APIClient, error) {
	return m.updateAPIClient(client, &audit)
}

func (m *Memory) updateAPIClient(client domain.APIClient, audit *domain.SecurityAuditEvent) (domain.APIClient, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.APIClient{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.apiClients[client.ID]
	if !ok {
		return domain.APIClient{}, ErrNotFound
	}
	if current.Revision != client.Revision {
		return domain.APIClient{}, ErrConflict
	}
	current.Name = client.Name
	current.Enabled = client.Enabled
	current.ExpiresAt = client.ExpiresAt
	current.Permissions = append([]string(nil), client.Permissions...)
	current.Revision++
	current.UpdatedAt = client.UpdatedAt
	m.apiClients[client.ID] = current
	m.appendSecurityAuditLocked(audit)
	return cloneAPIClient(current), nil
}

func (m *Memory) RotateAPIClientWithAudit(_ context.Context, client domain.APIClient, audit domain.SecurityAuditEvent) (domain.APIClient, error) {
	if err := validateSecurityAudit(&audit); err != nil {
		return domain.APIClient{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.apiClients[client.ID]
	if !ok {
		return domain.APIClient{}, ErrNotFound
	}
	if current.Revision != client.Revision {
		return domain.APIClient{}, ErrConflict
	}
	if m.apiClientTokens[string(client.TokenHash)] != "" {
		return domain.APIClient{}, ErrConflict
	}
	delete(m.apiClientTokens, string(current.TokenHash))
	current.TokenHash = append([]byte(nil), client.TokenHash...)
	current.TokenPrefix = client.TokenPrefix
	current.LastUsedAt = nil
	current.Revision++
	current.UpdatedAt = client.UpdatedAt
	m.apiClients[client.ID] = current
	m.apiClientTokens[string(current.TokenHash)] = current.ID
	m.appendSecurityAuditLocked(&audit)
	return cloneAPIClient(current), nil
}

func (m *Memory) TouchAPIClient(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	client, ok := m.apiClients[id]
	if !ok {
		return ErrNotFound
	}
	client.LastUsedAt = &now
	m.apiClients[id] = client
	return nil
}

func (m *Memory) RecordSecurityAudit(_ context.Context, event domain.SecurityAuditEvent) error {
	if err := validateSecurityAudit(&event); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appendSecurityAuditLocked(&event)
	return nil
}

func (m *Memory) appendSecurityAuditLocked(event *domain.SecurityAuditEvent) {
	if event == nil {
		return
	}
	value := *event
	value.ID = int64(len(m.securityAudits) + 1)
	value.Details = cloneMap(value.Details)
	m.securityAudits = append(m.securityAudits, value)
}

func (m *Memory) ListSecurityAudits(_ context.Context, limit int) ([]domain.SecurityAuditEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit < 1 || limit > len(m.securityAudits) {
		limit = len(m.securityAudits)
	}
	result := make([]domain.SecurityAuditEvent, 0, limit)
	for index := len(m.securityAudits) - 1; index >= 0 && len(result) < limit; index-- {
		event := m.securityAudits[index]
		event.Details = cloneMap(event.Details)
		result = append(result, event)
	}
	return result, nil
}

func (m *Memory) PublishIntegrationEvents(_ context.Context, clientID string, events []domain.IntegrationEvent, receivedAt time.Time) (domain.IntegrationPublishResult, error) {
	return m.publishIntegrationEvents(clientID, events, receivedAt, nil)
}

func (m *Memory) PublishIntegrationEventsWithAudit(_ context.Context, clientID string, events []domain.IntegrationEvent, receivedAt time.Time, audit domain.SecurityAuditEvent) (domain.IntegrationPublishResult, error) {
	return m.publishIntegrationEvents(clientID, events, receivedAt, &audit)
}

func (m *Memory) publishIntegrationEvents(clientID string, events []domain.IntegrationEvent, receivedAt time.Time, audit *domain.SecurityAuditEvent) (domain.IntegrationPublishResult, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.IntegrationPublishResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	result := domain.IntegrationPublishResult{Results: make([]domain.IntegrationEventResult, 0, len(events))}
	for _, event := range events {
		key := clientID + "\x00" + event.IdempotencyKey
		if _, exists := m.integrationEvents[key]; exists {
			result.Duplicates++
			result.Results = append(result.Results, domain.IntegrationEventResult{IdempotencyKey: event.IdempotencyKey, Status: "duplicate"})
			continue
		}
		event.APIClientID = clientID
		event.ReceivedAt = receivedAt
		event.Attributes = cloneMap(event.Attributes)
		m.integrationEvents[key] = event
		result.Accepted++
		result.Results = append(result.Results, domain.IntegrationEventResult{IdempotencyKey: event.IdempotencyKey, Status: "accepted"})
	}
	m.appendSecurityAuditLocked(securityAuditWithDetails(audit, map[string]any{"accepted": result.Accepted, "duplicates": result.Duplicates}))
	return result, nil
}

func (m *Memory) GetDataRetentionPolicy(context.Context) (domain.DataRetentionPolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.retentionPolicy, nil
}

func (m *Memory) UpdateDataRetentionPolicy(_ context.Context, policy domain.DataRetentionPolicy) (domain.DataRetentionPolicy, error) {
	return m.updateDataRetentionPolicy(policy, nil)
}

func (m *Memory) UpdateDataRetentionPolicyWithAudit(_ context.Context, policy domain.DataRetentionPolicy, audit domain.SecurityAuditEvent) (domain.DataRetentionPolicy, error) {
	return m.updateDataRetentionPolicy(policy, &audit)
}

func (m *Memory) updateDataRetentionPolicy(policy domain.DataRetentionPolicy, audit *domain.SecurityAuditEvent) (domain.DataRetentionPolicy, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.DataRetentionPolicy{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if policy.Revision != m.retentionPolicy.Revision {
		return domain.DataRetentionPolicy{}, ErrConflict
	}
	policy.Revision++
	m.retentionPolicy = policy
	m.appendSecurityAuditLocked(audit)
	return policy, nil
}

func (m *Memory) RunDataRetention(context.Context, time.Time) (domain.RetentionResult, error) {
	return m.runDataRetention(nil)
}

func (m *Memory) RunDataRetentionWithAudit(_ context.Context, _ time.Time, audit domain.SecurityAuditEvent) (domain.RetentionResult, error) {
	return m.runDataRetention(&audit)
}

func (m *Memory) runDataRetention(audit *domain.SecurityAuditEvent) (domain.RetentionResult, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.RetentionResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	result := domain.RetentionResult{}
	m.appendSecurityAuditLocked(securityAuditWithDetails(audit, map[string]any{"skipped": result.Skipped}))
	return result, nil
}

func (m *Memory) CreateMaintenanceRun(_ context.Context, run domain.MaintenanceRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.maintenanceRuns[run.ID]; exists {
		return ErrConflict
	}
	run.Result = cloneMap(run.Result)
	m.maintenanceRuns[run.ID] = run
	return nil
}

func (m *Memory) CompleteMaintenanceRun(_ context.Context, run domain.MaintenanceRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.maintenanceRuns[run.ID]; !exists {
		return ErrNotFound
	}
	run.Result = cloneMap(run.Result)
	m.maintenanceRuns[run.ID] = run
	return nil
}

func (m *Memory) ListMaintenanceRuns(_ context.Context, limit int) ([]domain.MaintenanceRun, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.MaintenanceRun, 0, len(m.maintenanceRuns))
	for _, run := range m.maintenanceRuns {
		run.Result = cloneMap(run.Result)
		result = append(result, run)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].StartedAt.After(result[j].StartedAt) })
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}

func decorateMemoryUser(user domain.User, roles map[string]domain.Role) domain.User {
	user = cloneSecurityUser(user)
	if role, ok := roles[user.RoleID]; ok {
		user.RoleName = role.Name
		user.Permissions = append([]string(nil), role.Permissions...)
	}
	return user
}

func cloneSecurityUser(user domain.User) domain.User {
	user.Permissions = append([]string(nil), user.Permissions...)
	if user.LastLoginAt != nil {
		value := *user.LastLoginAt
		user.LastLoginAt = &value
	}
	return user
}

func cloneAPIClient(client domain.APIClient) domain.APIClient {
	client.TokenHash = append([]byte(nil), client.TokenHash...)
	client.Permissions = append([]string(nil), client.Permissions...)
	if client.ExpiresAt != nil {
		value := *client.ExpiresAt
		client.ExpiresAt = &value
	}
	if client.LastUsedAt != nil {
		value := *client.LastUsedAt
		client.LastUsedAt = &value
	}
	return client
}

func cloneRoles(roles []domain.Role) []domain.Role {
	result := make([]domain.Role, len(roles))
	for index, role := range roles {
		role.Permissions = append([]string(nil), role.Permissions...)
		result[index] = role
	}
	return result
}

func roleMap(roles []domain.Role) map[string]domain.Role {
	result := make(map[string]domain.Role, len(roles))
	for _, role := range roles {
		result[role.ID] = role
	}
	return result
}

func memoryRoles() []domain.Role {
	read := []string{
		domain.PermissionDashboardRead, domain.PermissionInstancesRead, domain.PermissionResourcesRead,
		domain.PermissionUsageRead, domain.PermissionReliabilityRead, domain.PermissionTopologyRead,
		domain.PermissionEventsRead, domain.PermissionTenantsRead, domain.PermissionGovernanceRead,
		domain.PermissionDiagnosticsRead, domain.PermissionSettingsRead,
	}
	owner := []string{
		domain.PermissionDashboardRead, domain.PermissionInstancesRead, domain.PermissionInstancesManage,
		domain.PermissionResourcesRead, domain.PermissionResourcesManage, domain.PermissionUsageRead,
		domain.PermissionReliabilityRead, domain.PermissionReliabilityManage, domain.PermissionTopologyRead,
		domain.PermissionTopologyManage, domain.PermissionEventsRead, domain.PermissionEventsManage,
		domain.PermissionTenantsRead, domain.PermissionTenantsManage, domain.PermissionGovernanceRead,
		domain.PermissionGovernanceManage, domain.PermissionApprovalsApprove, domain.PermissionDiagnosticsRead,
		domain.PermissionSettingsRead, domain.PermissionSettingsManage, domain.PermissionUsersRead,
		domain.PermissionUsersManage, domain.PermissionAPIClientsManage, domain.PermissionAuditsRead,
		domain.PermissionBackupsRead, domain.PermissionBackupsManage, domain.PermissionIntegrationsPush,
		domain.PermissionSystemUpgrade,
	}
	admin := append([]string(nil), owner...)
	operator := []string{
		domain.PermissionDashboardRead, domain.PermissionInstancesRead, domain.PermissionInstancesManage,
		domain.PermissionResourcesRead, domain.PermissionResourcesManage, domain.PermissionUsageRead,
		domain.PermissionReliabilityRead, domain.PermissionTopologyRead, domain.PermissionEventsRead,
		domain.PermissionEventsManage, domain.PermissionTenantsRead, domain.PermissionTenantsManage,
		domain.PermissionGovernanceRead, domain.PermissionGovernanceManage, domain.PermissionDiagnosticsRead,
		domain.PermissionSettingsRead, domain.PermissionBackupsRead,
	}
	approver := append(append([]string(nil), read...), domain.PermissionApprovalsApprove)
	auditor := append(append([]string(nil), read...), domain.PermissionAuditsRead, domain.PermissionBackupsRead)
	return []domain.Role{
		{ID: domain.RoleOwner, Name: "所有者", Description: "完整权限", BuiltIn: true, Permissions: owner},
		{ID: domain.RoleAdmin, Name: "管理员", Description: "完整业务和普通用户管理权限，不能授予或修改所有者", BuiltIn: true, Permissions: admin},
		{ID: domain.RoleOperator, Name: "操作员", Description: "日常监控和管理", BuiltIn: true, Permissions: operator},
		{ID: domain.RoleApprover, Name: "审批员", Description: "只读与审批权限", BuiltIn: true, Permissions: approver},
		{ID: domain.RoleViewer, Name: "只读用户", Description: "只读业务权限", BuiltIn: true, Permissions: read},
		{ID: domain.RoleAuditor, Name: "审计员", Description: "只读与审计权限", BuiltIn: true, Permissions: auditor},
	}
}
