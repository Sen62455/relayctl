package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const retentionAdvisoryLock int64 = 0x5243544c5245544e
const bootstrapOwnerAdvisoryLock int64 = 0x5243544c4f574e52

const userSelectColumns = `
	u.id::text, u.username, u.display_name, u.password_hash, u.role_id, r.name,
	u.enabled, u.must_change_password, u.revision, u.last_login_at,
	COALESCE(u.created_by::text, ''), u.created_at, u.updated_at,
	COALESCE((SELECT array_agg(rp.permission_id ORDER BY rp.permission_id)
	          FROM auth_role_permissions rp WHERE rp.role_id = u.role_id), '{}'::text[])`

func scanUser(row rowScanner) (domain.User, error) {
	var user domain.User
	var lastLogin pgtype.Timestamptz
	if err := row.Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.PasswordHash, &user.RoleID, &user.RoleName,
		&user.Enabled, &user.MustChangePassword, &user.Revision, &lastLogin,
		&user.CreatedBy, &user.CreatedAt, &user.UpdatedAt, &user.Permissions,
	); err != nil {
		return domain.User{}, err
	}
	if lastLogin.Valid {
		value := lastLogin.Time
		user.LastLoginAt = &value
	}
	return user, nil
}

func (p *Postgres) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return 0, postgresError("count users", err)
	}
	return count, nil
}

func (p *Postgres) ListRoles(ctx context.Context) ([]domain.Role, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT r.id, r.name, r.description, r.built_in,
			COALESCE(array_agg(rp.permission_id ORDER BY rp.permission_id)
				FILTER (WHERE rp.permission_id IS NOT NULL), '{}'::text[])
		FROM auth_roles r
		LEFT JOIN auth_role_permissions rp ON rp.role_id = r.id
		GROUP BY r.id
		ORDER BY CASE r.id WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 WHEN 'operator' THEN 2 WHEN 'approver' THEN 3 WHEN 'viewer' THEN 4 ELSE 5 END, r.id`)
	if err != nil {
		return nil, postgresError("list roles", err)
	}
	defer rows.Close()
	result := make([]domain.Role, 0)
	for rows.Next() {
		var role domain.Role
		if err := rows.Scan(&role.ID, &role.Name, &role.Description, &role.BuiltIn, &role.Permissions); err != nil {
			return nil, postgresError("scan role", err)
		}
		result = append(result, role)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate roles", err)
	}
	return result, nil
}

func (p *Postgres) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id ORDER BY lower(u.username)`)
	if err != nil {
		return nil, postgresError("list users", err)
	}
	defer rows.Close()
	result := make([]domain.User, 0)
	for rows.Next() {
		user, scanErr := scanUser(rows)
		if scanErr != nil {
			return nil, postgresError("scan user", scanErr)
		}
		result = append(result, user)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate users", err)
	}
	return result, nil
}

func (p *Postgres) GetUser(ctx context.Context, id string) (domain.User, error) {
	uuid, err := lookupUUID(id)
	if err != nil {
		return domain.User{}, err
	}
	user, err := scanUser(p.pool.QueryRow(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id WHERE u.id=$1`, uuid))
	if err != nil {
		return domain.User{}, postgresError("get user", err)
	}
	return user, nil
}

func (p *Postgres) GetUserByUsername(ctx context.Context, username string) (domain.User, error) {
	user, err := scanUser(p.pool.QueryRow(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id WHERE lower(u.username)=lower($1)`, strings.TrimSpace(username)))
	if err != nil {
		return domain.User{}, postgresError("get user by username", err)
	}
	return user, nil
}

func (p *Postgres) CreateInitialOwner(ctx context.Context, user domain.User) (domain.User, error) {
	return p.createInitialOwner(ctx, user, nil)
}

func (p *Postgres) CreateInitialOwnerWithAudit(ctx context.Context, user domain.User, audit domain.SecurityAuditEvent) (domain.User, error) {
	return p.createInitialOwner(ctx, user, &audit)
}

func (p *Postgres) createInitialOwner(ctx context.Context, user domain.User, audit *domain.SecurityAuditEvent) (domain.User, error) {
	if user.RoleID != domain.RoleOwner {
		return domain.User{}, conflict("initial owner role")
	}
	id, err := lookupUUID(user.ID)
	if err != nil {
		return domain.User{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.User{}, postgresError("begin initial owner", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, bootstrapOwnerAdvisoryLock); err != nil {
		return domain.User{}, postgresError("lock initial owner", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users)`).Scan(&exists); err != nil {
		return domain.User{}, postgresError("check initial owner", err)
	}
	if exists {
		return domain.User{}, conflict("initial owner already exists")
	}
	_, err = tx.Exec(ctx, `INSERT INTO users (id,username,display_name,password_hash,role_id,enabled,must_change_password,revision,created_by,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,NULL,$9,$10)`, id, user.Username, user.DisplayName, user.PasswordHash, user.RoleID, user.Enabled, user.MustChangePassword, user.Revision, user.CreatedAt, user.UpdatedAt)
	if err != nil {
		return domain.User{}, postgresError("create initial owner", err)
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.User{}, err
	}
	created, err := scanUser(tx.QueryRow(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id WHERE u.id=$1`, id))
	if err != nil {
		return domain.User{}, postgresError("read initial owner", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "create initial owner"); err != nil {
		return domain.User{}, err
	}
	return created, nil
}

func (p *Postgres) CreateUser(ctx context.Context, user domain.User) (domain.User, error) {
	return p.createUser(ctx, user, nil)
}

func (p *Postgres) CreateUserWithAudit(ctx context.Context, user domain.User, audit domain.SecurityAuditEvent) (domain.User, error) {
	return p.createUser(ctx, user, &audit)
}

func (p *Postgres) createUser(ctx context.Context, user domain.User, audit *domain.SecurityAuditEvent) (domain.User, error) {
	id, err := lookupUUID(user.ID)
	if err != nil {
		return domain.User{}, err
	}
	var createdBy any
	if user.CreatedBy != "" {
		createdBy, err = lookupUUID(user.CreatedBy)
		if err != nil {
			return domain.User{}, err
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.User{}, postgresError("begin create user", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `
		INSERT INTO users (id,username,display_name,password_hash,role_id,enabled,must_change_password,revision,created_by,created_at,updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,1,$8,$9,$9)`, id, user.Username, user.DisplayName, user.PasswordHash,
		user.RoleID, user.Enabled, user.MustChangePassword, createdBy, user.CreatedAt)
	if err != nil {
		return domain.User{}, postgresError("create user", err)
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.User{}, err
	}
	created, err := scanUser(tx.QueryRow(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id WHERE u.id=$1`, id))
	if err != nil {
		return domain.User{}, postgresError("read created user", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "create user"); err != nil {
		return domain.User{}, err
	}
	return created, nil
}

func (p *Postgres) UpdateUser(ctx context.Context, user domain.User) (domain.User, error) {
	return p.updateUser(ctx, user, false, nil)
}

func (p *Postgres) UpdateUserWithAudit(ctx context.Context, user domain.User, revokeSessions bool, audit domain.SecurityAuditEvent) (domain.User, error) {
	return p.updateUser(ctx, user, revokeSessions, &audit)
}

func (p *Postgres) updateUser(ctx context.Context, user domain.User, revokeSessions bool, audit *domain.SecurityAuditEvent) (domain.User, error) {
	id, err := lookupUUID(user.ID)
	if err != nil {
		return domain.User{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.User{}, postgresError("begin update user", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, bootstrapOwnerAdvisoryLock); err != nil {
		return domain.User{}, postgresError("lock owner update", err)
	}
	var currentRole string
	var currentEnabled bool
	var currentRevision int64
	if err := tx.QueryRow(ctx, `SELECT role_id,enabled,revision FROM users WHERE id=$1 FOR UPDATE`, id).Scan(&currentRole, &currentEnabled, &currentRevision); err != nil {
		return domain.User{}, postgresError("get user for update", err)
	}
	if currentRevision != user.Revision {
		return domain.User{}, conflict("user revision")
	}
	if currentEnabled && currentRole == domain.RoleOwner && (!user.Enabled || user.RoleID != domain.RoleOwner) {
		var enabledOwners int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE enabled AND role_id=$1`, domain.RoleOwner).Scan(&enabledOwners); err != nil {
			return domain.User{}, postgresError("count enabled owners", err)
		}
		if enabledOwners <= 1 {
			return domain.User{}, conflict("last enabled owner")
		}
	}
	tag, err := tx.Exec(ctx, `
		UPDATE users SET display_name=$2,role_id=$3,enabled=$4,must_change_password=$5,
			revision=revision+1,updated_at=$6 WHERE id=$1 AND revision=$7`,
		id, user.DisplayName, user.RoleID, user.Enabled, user.MustChangePassword, user.UpdatedAt, user.Revision)
	if err != nil {
		return domain.User{}, postgresError("update user", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.User{}, conflict("user revision")
	}
	if revokeSessions {
		if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=$2 WHERE user_id=$1 AND revoked_at IS NULL`, id, user.UpdatedAt); err != nil {
			return domain.User{}, postgresError("revoke disabled user sessions", err)
		}
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.User{}, err
	}
	updated, err := scanUser(tx.QueryRow(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id WHERE u.id=$1`, id))
	if err != nil {
		return domain.User{}, postgresError("read updated user", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "update user"); err != nil {
		return domain.User{}, err
	}
	return updated, nil
}

func (p *Postgres) UpdateUserPassword(ctx context.Context, id, hash string, mustChange bool, revision int64, now time.Time) (domain.User, error) {
	return p.updateUserPassword(ctx, id, hash, mustChange, revision, "", now, nil)
}

func (p *Postgres) UpdateUserPasswordWithAudit(ctx context.Context, id, hash string, mustChange bool, revision int64, exceptSessionID string, now time.Time, audit domain.SecurityAuditEvent) (domain.User, error) {
	return p.updateUserPassword(ctx, id, hash, mustChange, revision, exceptSessionID, now, &audit)
}

func (p *Postgres) updateUserPassword(ctx context.Context, id, hash string, mustChange bool, revision int64, exceptSessionID string, now time.Time, audit *domain.SecurityAuditEvent) (domain.User, error) {
	uuid, err := lookupUUID(id)
	if err != nil {
		return domain.User{}, err
	}
	var except any
	if exceptSessionID != "" {
		except, err = lookupUUID(exceptSessionID)
		if err != nil {
			return domain.User{}, err
		}
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.User{}, postgresError("begin update user password", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash=$2,must_change_password=$3,revision=revision+1,updated_at=$4 WHERE id=$1 AND revision=$5`, uuid, hash, mustChange, now, revision)
	if err != nil {
		return domain.User{}, postgresError("update user password", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.User{}, conflict("user revision")
	}
	if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=$3 WHERE user_id=$1 AND revoked_at IS NULL AND ($2::uuid IS NULL OR id<>$2)`, uuid, except, now); err != nil {
		return domain.User{}, postgresError("revoke sessions after password update", err)
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.User{}, err
	}
	updated, err := scanUser(tx.QueryRow(ctx, `SELECT `+userSelectColumns+` FROM users u JOIN auth_roles r ON r.id=u.role_id WHERE u.id=$1`, uuid))
	if err != nil {
		return domain.User{}, postgresError("read password-updated user", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "update user password"); err != nil {
		return domain.User{}, err
	}
	return updated, nil
}

func (p *Postgres) RecordUserLogin(ctx context.Context, id string, now time.Time) error {
	uuid, err := lookupUUID(id)
	if err != nil {
		return err
	}
	if _, err := p.pool.Exec(ctx, `UPDATE users SET last_login_at=$2 WHERE id=$1`, uuid, now); err != nil {
		return postgresError("record user login", err)
	}
	return nil
}

func (p *Postgres) CreateAuthSession(ctx context.Context, session domain.AuthSession) error {
	return p.createAuthSession(ctx, session, 0, nil)
}

func (p *Postgres) CreateAuthSessionWithAudit(ctx context.Context, session domain.AuthSession, expectedUserRevision int64, audit domain.SecurityAuditEvent) error {
	return p.createAuthSession(ctx, session, expectedUserRevision, &audit)
}

func (p *Postgres) createAuthSession(ctx context.Context, session domain.AuthSession, expectedUserRevision int64, audit *domain.SecurityAuditEvent) error {
	id, err := lookupUUID(session.ID)
	if err != nil {
		return err
	}
	userID, err := lookupUUID(session.UserID)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return postgresError("begin create auth session", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var enabled bool
	var revision int64
	if err := tx.QueryRow(ctx, `SELECT enabled,revision FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&enabled, &revision); err != nil {
		return postgresError("lock session user", err)
	}
	if !enabled || expectedUserRevision > 0 && revision != expectedUserRevision {
		return conflict("session user changed")
	}
	_, err = tx.Exec(ctx, `INSERT INTO auth_sessions (id,user_id,token_hash,created_at,last_seen_at,idle_expires_at,expires_at) VALUES ($1,$2,$3,$4,$4,$5,$6)`,
		id, userID, session.TokenHash, session.CreatedAt, session.IdleExpiresAt, session.ExpiresAt)
	if err != nil {
		return postgresError("create auth session", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET last_login_at=$2 WHERE id=$1`, userID, session.CreatedAt); err != nil {
		return postgresError("record user login", err)
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return err
	}
	if err := commitSecurityTransaction(ctx, tx, "create auth session"); err != nil {
		return err
	}
	return nil
}

func (p *Postgres) GetAuthSessionByTokenHash(ctx context.Context, hash []byte, now time.Time) (domain.AuthSession, domain.User, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT s.id::text,s.user_id::text,s.token_hash,s.created_at,s.last_seen_at,s.idle_expires_at,s.expires_at,s.revoked_at,
			`+userSelectColumns+`
		FROM auth_sessions s
		JOIN users u ON u.id=s.user_id
		JOIN auth_roles r ON r.id=u.role_id
		WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.expires_at>$2 AND s.idle_expires_at>$2 AND u.enabled`, hash, now)
	var session domain.AuthSession
	var revoked pgtype.Timestamptz
	var user domain.User
	var lastLogin pgtype.Timestamptz
	err := row.Scan(&session.ID, &session.UserID, &session.TokenHash, &session.CreatedAt, &session.LastSeenAt,
		&session.IdleExpiresAt, &session.ExpiresAt, &revoked,
		&user.ID, &user.Username, &user.DisplayName, &user.PasswordHash, &user.RoleID, &user.RoleName,
		&user.Enabled, &user.MustChangePassword, &user.Revision, &lastLogin,
		&user.CreatedBy, &user.CreatedAt, &user.UpdatedAt, &user.Permissions)
	if err != nil {
		return domain.AuthSession{}, domain.User{}, postgresError("get auth session", err)
	}
	if revoked.Valid {
		value := revoked.Time
		session.RevokedAt = &value
	}
	if lastLogin.Valid {
		value := lastLogin.Time
		user.LastLoginAt = &value
	}
	return session, user, nil
}

func (p *Postgres) TouchAuthSession(ctx context.Context, id string, seenAt, idleExpiresAt time.Time) error {
	uuid, err := lookupUUID(id)
	if err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx, `UPDATE auth_sessions SET last_seen_at=$2,idle_expires_at=LEAST(expires_at,$3) WHERE id=$1 AND revoked_at IS NULL AND last_seen_at < ($2::timestamptz - interval '5 minutes')`, uuid, seenAt, idleExpiresAt)
	if err != nil {
		return postgresError("touch auth session", err)
	}
	return nil
}

func (p *Postgres) RevokeAuthSession(ctx context.Context, id string, now time.Time) error {
	return p.revokeAuthSession(ctx, id, now, nil)
}

func (p *Postgres) RevokeAuthSessionWithAudit(ctx context.Context, id string, now time.Time, audit domain.SecurityAuditEvent) error {
	return p.revokeAuthSession(ctx, id, now, &audit)
}

func (p *Postgres) revokeAuthSession(ctx context.Context, id string, now time.Time, audit *domain.SecurityAuditEvent) error {
	uuid, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return postgresError("begin revoke auth session", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at=COALESCE(revoked_at,$2) WHERE id=$1`, uuid, now); err != nil {
		return postgresError("revoke auth session", err)
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return err
	}
	if err := commitSecurityTransaction(ctx, tx, "revoke auth session"); err != nil {
		return err
	}
	return nil
}

func (p *Postgres) RevokeUserSessions(ctx context.Context, userID, exceptID string, now time.Time) error {
	userUUID, err := lookupUUID(userID)
	if err != nil {
		return err
	}
	var except any
	if exceptID != "" {
		except, err = lookupUUID(exceptID)
		if err != nil {
			return err
		}
	}
	_, err = p.pool.Exec(ctx, `UPDATE auth_sessions SET revoked_at=$3 WHERE user_id=$1 AND revoked_at IS NULL AND ($2::uuid IS NULL OR id<>$2)`, userUUID, except, now)
	if err != nil {
		return postgresError("revoke user sessions", err)
	}
	return nil
}

func (p *Postgres) DeleteExpiredAuthSessions(ctx context.Context, now time.Time) (int64, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM auth_sessions WHERE revoked_at IS NOT NULL OR expires_at<=$1 OR idle_expires_at<=$1`, now)
	if err != nil {
		return 0, postgresError("delete expired sessions", err)
	}
	return tag.RowsAffected(), nil
}

const apiClientSelectColumns = `c.id::text,c.name,c.token_prefix,c.token_hash,c.enabled,c.expires_at,c.last_used_at,c.revision,COALESCE(c.created_by::text,''),c.created_at,c.updated_at,
	COALESCE((SELECT array_agg(cp.permission_id ORDER BY cp.permission_id) FROM api_client_permissions cp WHERE cp.api_client_id=c.id),'{}'::text[])`

func scanAPIClient(row rowScanner) (domain.APIClient, error) {
	var client domain.APIClient
	var expires, lastUsed pgtype.Timestamptz
	if err := row.Scan(&client.ID, &client.Name, &client.TokenPrefix, &client.TokenHash, &client.Enabled,
		&expires, &lastUsed, &client.Revision, &client.CreatedBy, &client.CreatedAt, &client.UpdatedAt, &client.Permissions); err != nil {
		return domain.APIClient{}, err
	}
	if expires.Valid {
		value := expires.Time
		client.ExpiresAt = &value
	}
	if lastUsed.Valid {
		value := lastUsed.Time
		client.LastUsedAt = &value
	}
	return client, nil
}

func (p *Postgres) ListAPIClients(ctx context.Context) ([]domain.APIClient, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+apiClientSelectColumns+` FROM api_clients c ORDER BY lower(c.name)`)
	if err != nil {
		return nil, postgresError("list API clients", err)
	}
	defer rows.Close()
	result := make([]domain.APIClient, 0)
	for rows.Next() {
		client, scanErr := scanAPIClient(rows)
		if scanErr != nil {
			return nil, postgresError("scan API client", scanErr)
		}
		result = append(result, client)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate API clients", err)
	}
	return result, nil
}

func (p *Postgres) GetAPIClientByTokenHash(ctx context.Context, hash []byte, now time.Time) (domain.APIClient, error) {
	client, err := scanAPIClient(p.pool.QueryRow(ctx, `SELECT `+apiClientSelectColumns+` FROM api_clients c WHERE c.token_hash=$1 AND c.enabled AND (c.expires_at IS NULL OR c.expires_at>$2)`, hash, now))
	if err != nil {
		return domain.APIClient{}, postgresError("get API client", err)
	}
	return client, nil
}

func (p *Postgres) CreateAPIClient(ctx context.Context, client domain.APIClient) (domain.APIClient, error) {
	return p.createAPIClient(ctx, client, nil)
}

func (p *Postgres) CreateAPIClientWithAudit(ctx context.Context, client domain.APIClient, audit domain.SecurityAuditEvent) (domain.APIClient, error) {
	return p.createAPIClient(ctx, client, &audit)
}

func (p *Postgres) createAPIClient(ctx context.Context, client domain.APIClient, audit *domain.SecurityAuditEvent) (domain.APIClient, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.APIClient{}, postgresError("begin create API client", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	id, err := lookupUUID(client.ID)
	if err != nil {
		return domain.APIClient{}, err
	}
	var createdBy any
	if client.CreatedBy != "" {
		createdBy, err = lookupUUID(client.CreatedBy)
		if err != nil {
			return domain.APIClient{}, err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO api_clients (id,name,token_prefix,token_hash,enabled,expires_at,revision,created_by,created_at,updated_at) VALUES ($1,$2,$3,$4,$5,$6,1,$7,$8,$8)`, id, client.Name, client.TokenPrefix, client.TokenHash, client.Enabled, client.ExpiresAt, createdBy, client.CreatedAt)
	if err != nil {
		return domain.APIClient{}, postgresError("insert API client", err)
	}
	for _, permission := range client.Permissions {
		if _, err := tx.Exec(ctx, `INSERT INTO api_client_permissions (api_client_id,permission_id) VALUES ($1,$2)`, id, permission); err != nil {
			return domain.APIClient{}, postgresError("insert API client permission", err)
		}
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.APIClient{}, err
	}
	created, err := scanAPIClient(tx.QueryRow(ctx, `SELECT `+apiClientSelectColumns+` FROM api_clients c WHERE c.id=$1`, id))
	if err != nil {
		return domain.APIClient{}, postgresError("read created API client", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "create API client"); err != nil {
		return domain.APIClient{}, err
	}
	return created, nil
}

func (p *Postgres) UpdateAPIClient(ctx context.Context, client domain.APIClient) (domain.APIClient, error) {
	return p.updateAPIClient(ctx, client, nil)
}

func (p *Postgres) UpdateAPIClientWithAudit(ctx context.Context, client domain.APIClient, audit domain.SecurityAuditEvent) (domain.APIClient, error) {
	return p.updateAPIClient(ctx, client, &audit)
}

func (p *Postgres) updateAPIClient(ctx context.Context, client domain.APIClient, audit *domain.SecurityAuditEvent) (domain.APIClient, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.APIClient{}, postgresError("begin update API client", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	id, err := lookupUUID(client.ID)
	if err != nil {
		return domain.APIClient{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE api_clients SET name=$2,enabled=$3,expires_at=$4,revision=revision+1,updated_at=$5 WHERE id=$1 AND revision=$6`, id, client.Name, client.Enabled, client.ExpiresAt, client.UpdatedAt, client.Revision)
	if err != nil {
		return domain.APIClient{}, postgresError("update API client", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.APIClient{}, conflict("API client revision")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM api_client_permissions WHERE api_client_id=$1`, id); err != nil {
		return domain.APIClient{}, postgresError("replace API client permissions", err)
	}
	for _, permission := range client.Permissions {
		if _, err := tx.Exec(ctx, `INSERT INTO api_client_permissions (api_client_id,permission_id) VALUES ($1,$2)`, id, permission); err != nil {
			return domain.APIClient{}, postgresError("insert API client permission", err)
		}
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.APIClient{}, err
	}
	updated, err := scanAPIClient(tx.QueryRow(ctx, `SELECT `+apiClientSelectColumns+` FROM api_clients c WHERE c.id=$1`, id))
	if err != nil {
		return domain.APIClient{}, postgresError("read updated API client", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "update API client"); err != nil {
		return domain.APIClient{}, err
	}
	return updated, nil
}

func (p *Postgres) RotateAPIClientWithAudit(ctx context.Context, client domain.APIClient, audit domain.SecurityAuditEvent) (domain.APIClient, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.APIClient{}, postgresError("begin rotate API client", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	id, err := lookupUUID(client.ID)
	if err != nil {
		return domain.APIClient{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE api_clients SET token_prefix=$2,token_hash=$3,last_used_at=NULL,revision=revision+1,updated_at=$4 WHERE id=$1 AND revision=$5`, id, client.TokenPrefix, client.TokenHash, client.UpdatedAt, client.Revision)
	if err != nil {
		return domain.APIClient{}, postgresError("rotate API client", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.APIClient{}, conflict("API client revision")
	}
	if err := insertSecurityAudit(ctx, tx, &audit); err != nil {
		return domain.APIClient{}, err
	}
	updated, err := scanAPIClient(tx.QueryRow(ctx, `SELECT `+apiClientSelectColumns+` FROM api_clients c WHERE c.id=$1`, id))
	if err != nil {
		return domain.APIClient{}, postgresError("read rotated API client", err)
	}
	if err := commitSecurityTransaction(ctx, tx, "rotate API client"); err != nil {
		return domain.APIClient{}, err
	}
	return updated, nil
}

func (p *Postgres) TouchAPIClient(ctx context.Context, id string, now time.Time) error {
	uuid, err := lookupUUID(id)
	if err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx, `UPDATE api_clients SET last_used_at=$2 WHERE id=$1 AND (last_used_at IS NULL OR last_used_at < ($2::timestamptz - interval '5 minutes'))`, uuid, now)
	if err != nil {
		return postgresError("touch API client", err)
	}
	return nil
}

func (p *Postgres) RecordSecurityAudit(ctx context.Context, event domain.SecurityAuditEvent) error {
	return insertSecurityAudit(ctx, p.pool, &event)
}

type securityAuditExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func commitSecurityTransaction(ctx context.Context, tx pgx.Tx, operation string) error {
	if err := tx.Commit(ctx); err != nil {
		if errors.Is(err, pgx.ErrTxCommitRollback) {
			return postgresError("commit "+operation, err)
		}
		return fmt.Errorf("%w: %s: %v", ErrOutcomeUnknown, operation, err)
	}
	return nil
}

func insertSecurityAudit(ctx context.Context, executor securityAuditExecer, event *domain.SecurityAuditEvent) error {
	if event == nil {
		return nil
	}
	details, err := encodeSecurityAudit(*event)
	if err != nil {
		return err
	}
	_, err = executor.Exec(ctx, `INSERT INTO security_audit_events (actor_type,actor_id,actor_name,action,target_type,target_id,outcome,details,occurred_at) VALUES ($1,NULLIF($2,''),$3,$4,NULLIF($5,''),NULLIF($6,''),$7,$8::jsonb,$9)`, event.ActorType, event.ActorID, event.ActorName, event.Action, event.TargetType, event.TargetID, event.Outcome, string(details), event.OccurredAt)
	if err != nil {
		return postgresError("record security audit", err)
	}
	return nil
}

func (p *Postgres) ListSecurityAudits(ctx context.Context, limit int) ([]domain.SecurityAuditEvent, error) {
	if limit < 1 || limit > 500 {
		limit = 100
	}
	rows, err := p.pool.Query(ctx, `SELECT id,actor_type,COALESCE(actor_id,''),actor_name,action,COALESCE(target_type,''),COALESCE(target_id,''),outcome,details,occurred_at FROM security_audit_events ORDER BY occurred_at DESC,id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, postgresError("list security audits", err)
	}
	defer rows.Close()
	result := make([]domain.SecurityAuditEvent, 0)
	for rows.Next() {
		var event domain.SecurityAuditEvent
		var details []byte
		if err := rows.Scan(&event.ID, &event.ActorType, &event.ActorID, &event.ActorName, &event.Action, &event.TargetType, &event.TargetID, &event.Outcome, &details, &event.OccurredAt); err != nil {
			return nil, postgresError("scan security audit", err)
		}
		if err := json.Unmarshal(details, &event.Details); err != nil {
			return nil, postgresError("decode security audit", err)
		}
		result = append(result, event)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate security audits", err)
	}
	return result, nil
}

func (p *Postgres) PublishIntegrationEvents(ctx context.Context, clientID string, events []domain.IntegrationEvent, receivedAt time.Time) (domain.IntegrationPublishResult, error) {
	return p.publishIntegrationEvents(ctx, clientID, events, receivedAt, nil)
}

func (p *Postgres) PublishIntegrationEventsWithAudit(ctx context.Context, clientID string, events []domain.IntegrationEvent, receivedAt time.Time, audit domain.SecurityAuditEvent) (domain.IntegrationPublishResult, error) {
	return p.publishIntegrationEvents(ctx, clientID, events, receivedAt, &audit)
}

func (p *Postgres) publishIntegrationEvents(ctx context.Context, clientID string, events []domain.IntegrationEvent, receivedAt time.Time, audit *domain.SecurityAuditEvent) (domain.IntegrationPublishResult, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.IntegrationPublishResult{}, err
	}
	uuid, err := lookupUUID(clientID)
	if err != nil {
		return domain.IntegrationPublishResult{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.IntegrationPublishResult{}, postgresError("begin integration events", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result := domain.IntegrationPublishResult{Results: make([]domain.IntegrationEventResult, 0, len(events))}
	for _, event := range events {
		attributes, encodeErr := json.Marshal(nonNilMap(event.Attributes))
		if encodeErr != nil {
			return domain.IntegrationPublishResult{}, conflict("encode integration attributes")
		}
		id, idErr := lookupUUID(event.ID)
		if idErr != nil {
			return domain.IntegrationPublishResult{}, idErr
		}
		tag, insertErr := tx.Exec(ctx, `INSERT INTO integration_events (id,api_client_id,idempotency_key,event_type,occurred_at,severity,title,summary,attributes,received_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10) ON CONFLICT (api_client_id,idempotency_key) DO NOTHING`, id, uuid, event.IdempotencyKey, event.Type, event.OccurredAt, event.Severity, event.Title, event.Summary, string(attributes), receivedAt)
		if insertErr != nil {
			return domain.IntegrationPublishResult{}, postgresError("insert integration event", insertErr)
		}
		status := "accepted"
		if tag.RowsAffected() == 0 {
			status = "duplicate"
			result.Duplicates++
		} else {
			result.Accepted++
		}
		result.Results = append(result.Results, domain.IntegrationEventResult{IdempotencyKey: event.IdempotencyKey, Status: status})
	}
	audit = securityAuditWithDetails(audit, map[string]any{"accepted": result.Accepted, "duplicates": result.Duplicates})
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.IntegrationPublishResult{}, err
	}
	if err := commitSecurityTransaction(ctx, tx, "integration events"); err != nil {
		return domain.IntegrationPublishResult{}, err
	}
	return result, nil
}

func (p *Postgres) GetDataRetentionPolicy(ctx context.Context) (domain.DataRetentionPolicy, error) {
	var policy domain.DataRetentionPolicy
	err := p.pool.QueryRow(ctx, `SELECT enabled,raw_request_days,rollup_days,collection_run_days,config_snapshot_days,security_audit_days,integration_event_days,revision,updated_by,updated_at FROM data_retention_policies WHERE id='global'`).Scan(&policy.Enabled, &policy.RawRequestDays, &policy.RollupDays, &policy.CollectionRunDays, &policy.ConfigSnapshotDays, &policy.SecurityAuditDays, &policy.IntegrationEventDays, &policy.Revision, &policy.UpdatedBy, &policy.UpdatedAt)
	if err != nil {
		return domain.DataRetentionPolicy{}, postgresError("get retention policy", err)
	}
	return policy, nil
}

func (p *Postgres) UpdateDataRetentionPolicy(ctx context.Context, policy domain.DataRetentionPolicy) (domain.DataRetentionPolicy, error) {
	return p.updateDataRetentionPolicy(ctx, policy, nil)
}

func (p *Postgres) UpdateDataRetentionPolicyWithAudit(ctx context.Context, policy domain.DataRetentionPolicy, audit domain.SecurityAuditEvent) (domain.DataRetentionPolicy, error) {
	return p.updateDataRetentionPolicy(ctx, policy, &audit)
}

func (p *Postgres) updateDataRetentionPolicy(ctx context.Context, policy domain.DataRetentionPolicy, audit *domain.SecurityAuditEvent) (domain.DataRetentionPolicy, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.DataRetentionPolicy{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.DataRetentionPolicy{}, postgresError("begin retention policy update", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE data_retention_policies SET enabled=$1,raw_request_days=$2,rollup_days=$3,collection_run_days=$4,config_snapshot_days=$5,security_audit_days=$6,integration_event_days=$7,revision=revision+1,updated_by=$8,updated_at=$9 WHERE id='global' AND revision=$10`, policy.Enabled, policy.RawRequestDays, policy.RollupDays, policy.CollectionRunDays, policy.ConfigSnapshotDays, policy.SecurityAuditDays, policy.IntegrationEventDays, policy.UpdatedBy, policy.UpdatedAt, policy.Revision)
	if err != nil {
		return domain.DataRetentionPolicy{}, postgresError("update retention policy", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.DataRetentionPolicy{}, conflict("retention policy revision")
	}
	var updated domain.DataRetentionPolicy
	if err := tx.QueryRow(ctx, `SELECT enabled,raw_request_days,rollup_days,collection_run_days,config_snapshot_days,security_audit_days,integration_event_days,revision,updated_by,updated_at FROM data_retention_policies WHERE id='global'`).Scan(&updated.Enabled, &updated.RawRequestDays, &updated.RollupDays, &updated.CollectionRunDays, &updated.ConfigSnapshotDays, &updated.SecurityAuditDays, &updated.IntegrationEventDays, &updated.Revision, &updated.UpdatedBy, &updated.UpdatedAt); err != nil {
		return domain.DataRetentionPolicy{}, postgresError("read updated retention policy", err)
	}
	if err := insertSecurityAudit(ctx, tx, audit); err != nil {
		return domain.DataRetentionPolicy{}, err
	}
	if err := commitSecurityTransaction(ctx, tx, "retention policy update"); err != nil {
		return domain.DataRetentionPolicy{}, err
	}
	return updated, nil
}

func (p *Postgres) RunDataRetention(ctx context.Context, now time.Time) (domain.RetentionResult, error) {
	return p.runDataRetention(ctx, now, nil)
}

func (p *Postgres) RunDataRetentionWithAudit(ctx context.Context, now time.Time, audit domain.SecurityAuditEvent) (domain.RetentionResult, error) {
	return p.runDataRetention(ctx, now, &audit)
}

func (p *Postgres) runDataRetention(ctx context.Context, now time.Time, audit *domain.SecurityAuditEvent) (domain.RetentionResult, error) {
	if err := validateSecurityAudit(audit); err != nil {
		return domain.RetentionResult{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.RetentionResult{}, postgresError("begin retention", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, retentionAdvisoryLock).Scan(&locked); err != nil {
		return domain.RetentionResult{}, postgresError("lock retention", err)
	}
	if !locked {
		result := domain.RetentionResult{Skipped: true}
		if err := insertSecurityAudit(ctx, tx, securityAuditWithDetails(audit, map[string]any{"skipped": true})); err != nil {
			return result, err
		}
		if err := commitSecurityTransaction(ctx, tx, "skipped retention"); err != nil {
			return result, err
		}
		return result, nil
	}
	var policy domain.DataRetentionPolicy
	if err := tx.QueryRow(ctx, `SELECT enabled,raw_request_days,rollup_days,collection_run_days,config_snapshot_days,security_audit_days,integration_event_days,revision,updated_by,updated_at FROM data_retention_policies WHERE id='global' FOR UPDATE`).Scan(&policy.Enabled, &policy.RawRequestDays, &policy.RollupDays, &policy.CollectionRunDays, &policy.ConfigSnapshotDays, &policy.SecurityAuditDays, &policy.IntegrationEventDays, &policy.Revision, &policy.UpdatedBy, &policy.UpdatedAt); err != nil {
		return domain.RetentionResult{}, postgresError("read retention policy", err)
	}
	if !policy.Enabled {
		result := domain.RetentionResult{Skipped: true}
		if err := insertSecurityAudit(ctx, tx, securityAuditWithDetails(audit, map[string]any{"skipped": true})); err != nil {
			return result, err
		}
		if err := commitSecurityTransaction(ctx, tx, "disabled retention"); err != nil {
			return result, err
		}
		return result, nil
	}
	result := domain.RetentionResult{}
	// Whole-hour handoff keeps one stable granularity at the raw/rollup boundary.
	// One statement aggregates exactly the rows returned by its DELETE snapshot.
	rawCutoff := now.AddDate(0, 0, -policy.RawRequestDays).UTC().Truncate(time.Hour)
	err = tx.QueryRow(ctx, `
		WITH moved AS MATERIALIZED (
			DELETE FROM request_observations
			WHERE occurred_at < $1
			RETURNING *
		), bucketed AS (
			SELECT observation.*,
				width_bucket(observation.latency_ms, ARRAY[
					0, 10, 25, 50, 100, 200, 300, 500, 750,
					1000, 1500, 2000, 3000, 5000, 7500, 10000, 15000,
					30000, 60000, 120000, 300000, 600000, 1200000, 3600000
				]::bigint[]) AS latency_bucket
			FROM moved observation
		), aggregated AS (
			SELECT instance_id, source, date_trunc('hour', occurred_at) AS bucket_start,
				count(*) AS requests,
				count(*) FILTER (WHERE outcome = 'success') AS successes,
				count(*) FILTER (WHERE outcome = 'error') AS errors,
				count(*) FILTER (WHERE outcome = 'unknown') AS unknowns,
				count(latency_ms) AS latency_samples,
				COALESCE(sum(latency_ms), 0) AS latency_sum_ms,
				(percentile_cont(0.50) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE latency_ms IS NOT NULL))::bigint AS p50_latency_ms,
				(percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE latency_ms IS NOT NULL))::bigint AS p95_latency_ms,
				(percentile_cont(0.99) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE latency_ms IS NOT NULL))::bigint AS p99_latency_ms,
				COALESCE(sum(input_tokens), 0) AS input_tokens,
				COALESCE(sum(output_tokens), 0) AS output_tokens,
				COALESCE(sum(charge_microunits), 0) AS charge_microunits,
				COALESCE(sum(cost_microunits), 0) AS cost_microunits,
				ARRAY[
					count(latency_ms) FILTER (WHERE latency_bucket = 1), count(latency_ms) FILTER (WHERE latency_bucket = 2),
					count(latency_ms) FILTER (WHERE latency_bucket = 3), count(latency_ms) FILTER (WHERE latency_bucket = 4),
					count(latency_ms) FILTER (WHERE latency_bucket = 5), count(latency_ms) FILTER (WHERE latency_bucket = 6),
					count(latency_ms) FILTER (WHERE latency_bucket = 7), count(latency_ms) FILTER (WHERE latency_bucket = 8),
					count(latency_ms) FILTER (WHERE latency_bucket = 9), count(latency_ms) FILTER (WHERE latency_bucket = 10),
					count(latency_ms) FILTER (WHERE latency_bucket = 11), count(latency_ms) FILTER (WHERE latency_bucket = 12),
					count(latency_ms) FILTER (WHERE latency_bucket = 13), count(latency_ms) FILTER (WHERE latency_bucket = 14),
					count(latency_ms) FILTER (WHERE latency_bucket = 15), count(latency_ms) FILTER (WHERE latency_bucket = 16),
					count(latency_ms) FILTER (WHERE latency_bucket = 17), count(latency_ms) FILTER (WHERE latency_bucket = 18),
					count(latency_ms) FILTER (WHERE latency_bucket = 19), count(latency_ms) FILTER (WHERE latency_bucket = 20),
					count(latency_ms) FILTER (WHERE latency_bucket = 21), count(latency_ms) FILTER (WHERE latency_bucket = 22),
					count(latency_ms) FILTER (WHERE latency_bucket = 23), count(latency_ms) FILTER (WHERE latency_bucket = 24)
				]::bigint[] AS latency_histogram,
				ARRAY[
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'client'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'channel'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'account'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'rate_limit'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'quota'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'model'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class = 'upstream'),
					count(*) FILTER (WHERE outcome = 'error' AND error_class NOT IN ('client','channel','account','rate_limit','quota','model','upstream'))
				]::bigint[] AS error_class_counts
			FROM bucketed
			GROUP BY instance_id, source, date_trunc('hour', occurred_at)
		), upserted AS (
			INSERT INTO request_rollups_hourly (
			instance_id, source, bucket_start, requests, successes, errors, unknowns,
			latency_samples, latency_sum_ms, p50_latency_ms, p95_latency_ms, p99_latency_ms,
			input_tokens, output_tokens, charge_microunits, cost_microunits,
			latency_histogram, error_class_counts, created_at
		)
			SELECT instance_id, source, bucket_start, requests, successes, errors, unknowns,
			latency_samples, latency_sum_ms, p50_latency_ms, p95_latency_ms, p99_latency_ms,
			input_tokens, output_tokens, charge_microunits, cost_microunits,
			latency_histogram, error_class_counts, $2
			FROM aggregated
			ON CONFLICT (instance_id, source, bucket_start) DO UPDATE SET
			requests = request_rollups_hourly.requests + EXCLUDED.requests,
			successes = request_rollups_hourly.successes + EXCLUDED.successes,
			errors = request_rollups_hourly.errors + EXCLUDED.errors,
			unknowns = request_rollups_hourly.unknowns + EXCLUDED.unknowns,
			latency_samples = request_rollups_hourly.latency_samples + EXCLUDED.latency_samples,
			latency_sum_ms = request_rollups_hourly.latency_sum_ms + EXCLUDED.latency_sum_ms,
			latency_histogram = relayctl_add_bigint_arrays(request_rollups_hourly.latency_histogram, EXCLUDED.latency_histogram),
			error_class_counts = relayctl_add_bigint_arrays(request_rollups_hourly.error_class_counts, EXCLUDED.error_class_counts),
			p50_latency_ms = relayctl_histogram_percentile(relayctl_add_bigint_arrays(request_rollups_hourly.latency_histogram, EXCLUDED.latency_histogram), 0.50),
			p95_latency_ms = relayctl_histogram_percentile(relayctl_add_bigint_arrays(request_rollups_hourly.latency_histogram, EXCLUDED.latency_histogram), 0.95),
			p99_latency_ms = relayctl_histogram_percentile(relayctl_add_bigint_arrays(request_rollups_hourly.latency_histogram, EXCLUDED.latency_histogram), 0.99),
			input_tokens = request_rollups_hourly.input_tokens + EXCLUDED.input_tokens,
			output_tokens = request_rollups_hourly.output_tokens + EXCLUDED.output_tokens,
				charge_microunits = request_rollups_hourly.charge_microunits + EXCLUDED.charge_microunits,
				cost_microunits = request_rollups_hourly.cost_microunits + EXCLUDED.cost_microunits
			RETURNING 1
		)
		SELECT (SELECT count(*) FROM moved), (SELECT count(*) FROM upserted)`, rawCutoff, now).Scan(&result.RequestObservationsPurged, &result.RollupsWritten)
	if err != nil {
		return result, postgresError("roll up requests", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM request_rollups_hourly WHERE bucket_start<$1`, now.AddDate(0, 0, -policy.RollupDays))
	if err != nil {
		return result, postgresError("purge request rollups", err)
	}
	result.RollupsPurged = tag.RowsAffected()
	if tag, err = tx.Exec(ctx, `DELETE FROM collection_runs WHERE started_at<$1 AND status<>'running'`, now.AddDate(0, 0, -policy.CollectionRunDays)); err != nil {
		return result, postgresError("purge collection runs", err)
	}
	result.CollectionRunsPurged = tag.RowsAffected()
	if tag, err = tx.Exec(ctx, `DELETE FROM config_snapshots cs WHERE cs.observed_at<$1 AND NOT EXISTS(SELECT 1 FROM config_drifts d WHERE d.snapshot_id=cs.id AND d.status='open') AND cs.id NOT IN (SELECT DISTINCT ON(resource_id,form_id) id FROM config_snapshots ORDER BY resource_id,form_id,observed_at DESC,id DESC)`, now.AddDate(0, 0, -policy.ConfigSnapshotDays)); err != nil {
		return result, postgresError("purge config snapshots", err)
	}
	result.ConfigSnapshotsPurged = tag.RowsAffected()
	if tag, err = tx.Exec(ctx, `DELETE FROM security_audit_events WHERE occurred_at<$1`, now.AddDate(0, 0, -policy.SecurityAuditDays)); err != nil {
		return result, postgresError("purge security audits", err)
	}
	result.SecurityAuditsPurged = tag.RowsAffected()
	if tag, err = tx.Exec(ctx, `DELETE FROM integration_events WHERE received_at<$1`, now.AddDate(0, 0, -policy.IntegrationEventDays)); err != nil {
		return result, postgresError("purge integration events", err)
	}
	result.IntegrationEventsPurged = tag.RowsAffected()
	if err := insertSecurityAudit(ctx, tx, securityAuditWithDetails(audit, map[string]any{"skipped": false})); err != nil {
		return result, err
	}
	if err := commitSecurityTransaction(ctx, tx, "retention"); err != nil {
		return result, err
	}
	return result, nil
}

func (p *Postgres) CreateMaintenanceRun(ctx context.Context, run domain.MaintenanceRun) error {
	id, err := lookupUUID(run.ID)
	if err != nil {
		return err
	}
	result, err := json.Marshal(nonNilMap(run.Result))
	if err != nil {
		return conflict("encode maintenance result")
	}
	_, err = p.pool.Exec(ctx, `INSERT INTO maintenance_runs (id,run_type,status,artifact_name,artifact_bytes,checksum_sha256,result,error_code,started_at,finished_at) VALUES ($1,$2,$3,NULLIF($4,''),$5,NULLIF($6,''),$7::jsonb,NULLIF($8,''),$9,$10)`, id, run.Type, run.Status, run.ArtifactName, run.ArtifactBytes, run.ChecksumSHA256, string(result), run.ErrorCode, run.StartedAt, run.FinishedAt)
	if err != nil {
		return postgresError("create maintenance run", err)
	}
	return nil
}

func (p *Postgres) CompleteMaintenanceRun(ctx context.Context, run domain.MaintenanceRun) error {
	id, err := lookupUUID(run.ID)
	if err != nil {
		return err
	}
	result, err := json.Marshal(nonNilMap(run.Result))
	if err != nil {
		return conflict("encode maintenance result")
	}
	tag, err := p.pool.Exec(ctx, `UPDATE maintenance_runs SET status=$2,artifact_name=NULLIF($3,''),artifact_bytes=$4,checksum_sha256=NULLIF($5,''),result=$6::jsonb,error_code=NULLIF($7,''),finished_at=$8 WHERE id=$1 AND status='running'`, id, run.Status, run.ArtifactName, run.ArtifactBytes, run.ChecksumSHA256, string(result), run.ErrorCode, run.FinishedAt)
	if err != nil {
		return postgresError("complete maintenance run", err)
	}
	if tag.RowsAffected() != 1 {
		return conflict("maintenance run state")
	}
	return nil
}

func (p *Postgres) ListMaintenanceRuns(ctx context.Context, limit int) ([]domain.MaintenanceRun, error) {
	if limit < 1 || limit > 500 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `SELECT id::text,run_type,status,COALESCE(artifact_name,''),artifact_bytes,COALESCE(checksum_sha256,''),result,COALESCE(error_code,''),started_at,finished_at FROM maintenance_runs ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, postgresError("list maintenance runs", err)
	}
	defer rows.Close()
	result := make([]domain.MaintenanceRun, 0)
	for rows.Next() {
		var run domain.MaintenanceRun
		var bytesValue pgtype.Int8
		var finished pgtype.Timestamptz
		var payload []byte
		if err := rows.Scan(&run.ID, &run.Type, &run.Status, &run.ArtifactName, &bytesValue, &run.ChecksumSHA256, &payload, &run.ErrorCode, &run.StartedAt, &finished); err != nil {
			return nil, postgresError("scan maintenance run", err)
		}
		if bytesValue.Valid {
			value := bytesValue.Int64
			run.ArtifactBytes = &value
		}
		if finished.Valid {
			value := finished.Time
			run.FinishedAt = &value
		}
		if err := json.Unmarshal(payload, &run.Result); err != nil {
			return nil, postgresError("decode maintenance result", err)
		}
		result = append(result, run)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate maintenance runs", err)
	}
	return result, nil
}
