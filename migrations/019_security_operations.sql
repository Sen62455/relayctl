CREATE TABLE auth_permissions (
    id text PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL,
    CHECK (id ~ '^[a-z][a-z0-9_.-]{2,79}$'),
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    CHECK (char_length(btrim(description)) BETWEEN 1 AND 500)
);

CREATE TABLE auth_roles (
    id text PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL,
    built_in boolean NOT NULL DEFAULT true,
    CHECK (id ~ '^[a-z][a-z0-9_-]{2,31}$'),
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 80),
    CHECK (char_length(btrim(description)) BETWEEN 1 AND 500)
);

CREATE TABLE auth_role_permissions (
    role_id text NOT NULL REFERENCES auth_roles(id) ON DELETE CASCADE,
    permission_id text NOT NULL REFERENCES auth_permissions(id) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission_id)
);

CREATE INDEX auth_role_permissions_permission_idx
    ON auth_role_permissions (permission_id, role_id);

CREATE TABLE users (
    id uuid PRIMARY KEY,
    username text NOT NULL,
    display_name text NOT NULL,
    password_hash text NOT NULL,
    role_id text NOT NULL REFERENCES auth_roles(id),
    enabled boolean NOT NULL DEFAULT true,
    must_change_password boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    last_login_at timestamptz,
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (username ~ '^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$'),
    CHECK (char_length(btrim(display_name)) BETWEEN 1 AND 120),
    CHECK (char_length(password_hash) BETWEEN 32 AND 512)
);

CREATE UNIQUE INDEX users_normalized_username_idx ON users (lower(username));
CREATE INDEX users_role_idx ON users (role_id);
CREATE INDEX users_created_by_idx ON users (created_by) WHERE created_by IS NOT NULL;

CREATE TABLE auth_sessions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    idle_expires_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CHECK (last_seen_at >= created_at),
    CHECK (idle_expires_at > created_at),
    CHECK (expires_at > created_at)
);

CREATE INDEX auth_sessions_user_active_idx
    ON auth_sessions (user_id, expires_at DESC)
    WHERE revoked_at IS NULL;
CREATE INDEX auth_sessions_expiry_idx
    ON auth_sessions (LEAST(idle_expires_at, expires_at))
    WHERE revoked_at IS NULL;

CREATE TABLE api_clients (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    token_prefix text NOT NULL,
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    enabled boolean NOT NULL DEFAULT true,
    expires_at timestamptz,
    last_used_at timestamptz,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 120),
    CHECK (token_prefix ~ '^rctl_[A-Za-z0-9_-]{8,20}$'),
    CHECK (expires_at IS NULL OR expires_at > created_at)
);

CREATE INDEX api_clients_active_idx ON api_clients (enabled, expires_at);
CREATE INDEX api_clients_created_by_idx ON api_clients (created_by) WHERE created_by IS NOT NULL;

CREATE TABLE api_client_permissions (
    api_client_id uuid NOT NULL REFERENCES api_clients(id) ON DELETE CASCADE,
    permission_id text NOT NULL REFERENCES auth_permissions(id) ON DELETE CASCADE,
    PRIMARY KEY (api_client_id, permission_id)
);

CREATE INDEX api_client_permissions_permission_idx
    ON api_client_permissions (permission_id, api_client_id);

CREATE TABLE security_audit_events (
    id bigserial PRIMARY KEY,
    actor_type text NOT NULL CHECK (actor_type IN ('user', 'api_client', 'system', 'anonymous')),
    actor_id text,
    actor_name text NOT NULL,
    action text NOT NULL,
    target_type text,
    target_id text,
    outcome text NOT NULL CHECK (outcome IN ('succeeded', 'failed', 'denied')),
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL,
    CHECK (actor_id IS NULL OR char_length(actor_id) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(actor_name)) BETWEEN 1 AND 128),
    CHECK (action ~ '^[a-z][a-z0-9_.-]{2,99}$'),
    CHECK (target_type IS NULL OR char_length(target_type) BETWEEN 1 AND 80),
    CHECK (target_id IS NULL OR char_length(target_id) BETWEEN 1 AND 160),
    CHECK (jsonb_typeof(details) = 'object')
);

CREATE INDEX security_audit_events_time_idx ON security_audit_events (occurred_at DESC, id DESC);
CREATE INDEX security_audit_events_actor_idx
    ON security_audit_events (actor_type, actor_id, occurred_at DESC)
    WHERE actor_id IS NOT NULL;

CREATE TABLE integration_events (
    id uuid PRIMARY KEY,
    api_client_id uuid NOT NULL REFERENCES api_clients(id) ON DELETE CASCADE,
    idempotency_key text NOT NULL,
    event_type text NOT NULL,
    occurred_at timestamptz NOT NULL,
    severity text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    title text NOT NULL,
    summary text NOT NULL DEFAULT '',
    attributes jsonb NOT NULL DEFAULT '{}'::jsonb,
    received_at timestamptz NOT NULL,
    UNIQUE (api_client_id, idempotency_key),
    CHECK (char_length(btrim(idempotency_key)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(event_type)) BETWEEN 1 AND 100),
    CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    CHECK (char_length(summary) <= 2000),
    CHECK (jsonb_typeof(attributes) = 'object')
);

CREATE INDEX integration_events_time_idx ON integration_events (occurred_at DESC, id DESC);
CREATE INDEX integration_events_client_time_idx ON integration_events (api_client_id, received_at DESC);

CREATE TABLE request_rollups_hourly (
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    source text NOT NULL,
    bucket_start timestamptz NOT NULL,
    requests bigint NOT NULL CHECK (requests >= 0),
    successes bigint NOT NULL CHECK (successes >= 0),
    errors bigint NOT NULL CHECK (errors >= 0),
    unknowns bigint NOT NULL CHECK (unknowns >= 0),
    latency_samples bigint NOT NULL CHECK (latency_samples >= 0),
    latency_sum_ms numeric(30, 0) NOT NULL CHECK (latency_sum_ms >= 0),
    p50_latency_ms bigint,
    p95_latency_ms bigint,
    p99_latency_ms bigint,
    input_tokens numeric(30, 0) NOT NULL CHECK (input_tokens >= 0),
    output_tokens numeric(30, 0) NOT NULL CHECK (output_tokens >= 0),
    charge_microunits numeric(30, 0) NOT NULL CHECK (charge_microunits >= 0),
    cost_microunits numeric(30, 0) NOT NULL CHECK (cost_microunits >= 0),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (instance_id, source, bucket_start),
    CHECK (date_trunc('hour', bucket_start) = bucket_start)
);

CREATE INDEX request_rollups_hourly_time_idx ON request_rollups_hourly (bucket_start DESC);

CREATE TABLE data_retention_policies (
    id text PRIMARY KEY,
    enabled boolean NOT NULL DEFAULT true,
    raw_request_days integer NOT NULL CHECK (raw_request_days BETWEEN 7 AND 365),
    rollup_days integer NOT NULL CHECK (rollup_days BETWEEN 30 AND 3650),
    collection_run_days integer NOT NULL CHECK (collection_run_days BETWEEN 7 AND 730),
    config_snapshot_days integer NOT NULL CHECK (config_snapshot_days BETWEEN 30 AND 3650),
    security_audit_days integer NOT NULL CHECK (security_audit_days BETWEEN 30 AND 3650),
    integration_event_days integer NOT NULL CHECK (integration_event_days BETWEEN 7 AND 3650),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_by text NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (id = 'global'),
    CHECK (rollup_days >= raw_request_days),
    CHECK (char_length(btrim(updated_by)) BETWEEN 1 AND 128)
);

INSERT INTO data_retention_policies (
    id, enabled, raw_request_days, rollup_days, collection_run_days,
    config_snapshot_days, security_audit_days, integration_event_days,
    updated_by, updated_at
) VALUES ('global', true, 30, 730, 90, 365, 730, 180, 'system', now());

CREATE TABLE maintenance_runs (
    id uuid PRIMARY KEY,
    run_type text NOT NULL CHECK (run_type IN ('retention', 'backup', 'restore_drill')),
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'skipped')),
    artifact_name text,
    artifact_bytes bigint CHECK (artifact_bytes IS NULL OR artifact_bytes >= 0),
    checksum_sha256 text CHECK (checksum_sha256 IS NULL OR checksum_sha256 ~ '^[0-9a-f]{64}$'),
    result jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_code text,
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    CHECK (artifact_name IS NULL OR (char_length(artifact_name) BETWEEN 1 AND 240 AND artifact_name = replace(artifact_name, '/', '') AND artifact_name = replace(artifact_name, chr(92), ''))),
    CHECK (jsonb_typeof(result) = 'object'),
    CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 100),
    CHECK (finished_at IS NULL OR finished_at >= started_at)
);

CREATE INDEX maintenance_runs_type_time_idx ON maintenance_runs (run_type, started_at DESC);
CREATE INDEX maintenance_runs_running_idx ON maintenance_runs (started_at)
    WHERE status = 'running';

INSERT INTO auth_permissions (id, name, description) VALUES
    ('dashboard.read', '查看总览', '读取控制台摘要和运行状态'),
    ('instances.read', '查看实例', '读取实例配置和能力状态'),
    ('instances.manage', '管理实例', '创建、修改、同步实例和凭证'),
    ('resources.read', '查看资源', '读取资源目录和详情'),
    ('resources.manage', '管理资源', '执行固定资源动作、表单和批量任务'),
    ('usage.read', '查看用量', '读取用量、成本和租户经济数据'),
    ('reliability.read', '查看可靠性', '读取请求、SLO 和容量分析'),
    ('reliability.manage', '管理 SLO', '修改 SLO 策略'),
    ('topology.read', '查看拓扑', '读取关系和归因分析'),
    ('topology.manage', '管理拓扑', '创建和修改实例关系'),
    ('events.read', '查看事件', '读取告警、时间线和投递历史'),
    ('events.manage', '管理事件', '配置规则、通知和处置事件'),
    ('tenants.read', '查看租户', '读取租户、令牌和计费数据'),
    ('tenants.manage', '管理租户', '提交租户余额、额度和令牌变更'),
    ('governance.read', '查看治理', '读取快照、漂移、建议和变更'),
    ('governance.manage', '管理治理', '维护期望状态、窗口、运行手册和提交建议'),
    ('approvals.approve', '批准变更', '批准或拒绝管理及治理变更'),
    ('diagnostics.read', '查看诊断', '读取采集诊断和能力矩阵'),
    ('settings.read', '查看设置', '读取系统、安全和维护状态'),
    ('settings.manage', '管理设置', '修改系统级策略和升级设置'),
    ('users.read', '查看用户', '读取用户、角色和会话摘要'),
    ('users.manage', '管理用户', '创建、修改、停用和重置用户'),
    ('api_clients.manage', '管理 API 客户端', '创建、轮换和撤销第三方客户端令牌'),
    ('audits.read', '查看安全审计', '读取登录、授权和管理审计'),
    ('backups.read', '查看备份', '读取备份、恢复演练和保留状态'),
    ('backups.manage', '管理备份', '触发备份、恢复演练和保留任务'),
    ('integrations.publish', '发布集成事件', '向标准集成端点发布归一化事件'),
    ('system.upgrade', '检查升级', '读取和刷新正式版本升级信息');

INSERT INTO auth_roles (id, name, description) VALUES
    ('owner', '所有者', '完整权限，包括用户、API 客户端和系统管理'),
    ('admin', '管理员', '完整业务管理权限，不可授予或修改所有者'),
    ('operator', '操作员', '监控、实例、资源、告警和治理建议操作'),
    ('approver', '审批员', '读取全局状态并批准管理及治理变更'),
    ('viewer', '只读用户', '只读查看业务、治理和运行状态'),
    ('auditor', '审计员', '只读查看业务状态和安全审计');

INSERT INTO auth_role_permissions (role_id, permission_id)
SELECT 'owner', id FROM auth_permissions;

INSERT INTO auth_role_permissions (role_id, permission_id)
SELECT 'admin', id FROM auth_permissions
WHERE id NOT IN ('users.manage');

INSERT INTO auth_role_permissions (role_id, permission_id) VALUES
    ('operator', 'dashboard.read'), ('operator', 'instances.read'), ('operator', 'instances.manage'),
    ('operator', 'resources.read'), ('operator', 'resources.manage'), ('operator', 'usage.read'),
    ('operator', 'reliability.read'), ('operator', 'topology.read'), ('operator', 'events.read'),
    ('operator', 'events.manage'), ('operator', 'tenants.read'), ('operator', 'tenants.manage'),
    ('operator', 'governance.read'), ('operator', 'governance.manage'), ('operator', 'diagnostics.read'),
    ('operator', 'settings.read'), ('operator', 'backups.read'),
    ('approver', 'dashboard.read'), ('approver', 'instances.read'), ('approver', 'resources.read'),
    ('approver', 'usage.read'), ('approver', 'reliability.read'), ('approver', 'topology.read'),
    ('approver', 'events.read'), ('approver', 'tenants.read'), ('approver', 'governance.read'),
    ('approver', 'approvals.approve'), ('approver', 'diagnostics.read'), ('approver', 'settings.read'),
    ('viewer', 'dashboard.read'), ('viewer', 'instances.read'), ('viewer', 'resources.read'),
    ('viewer', 'usage.read'), ('viewer', 'reliability.read'), ('viewer', 'topology.read'),
    ('viewer', 'events.read'), ('viewer', 'tenants.read'), ('viewer', 'governance.read'),
    ('viewer', 'diagnostics.read'), ('viewer', 'settings.read'),
    ('auditor', 'dashboard.read'), ('auditor', 'instances.read'), ('auditor', 'resources.read'),
    ('auditor', 'usage.read'), ('auditor', 'reliability.read'), ('auditor', 'topology.read'),
    ('auditor', 'events.read'), ('auditor', 'tenants.read'), ('auditor', 'governance.read'),
    ('auditor', 'diagnostics.read'), ('auditor', 'settings.read'), ('auditor', 'audits.read'),
    ('auditor', 'backups.read');
