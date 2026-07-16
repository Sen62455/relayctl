CREATE TABLE config_snapshots (
    id uuid PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    platform text NOT NULL,
    resource_kind text NOT NULL,
    form_id text NOT NULL,
    source text NOT NULL CHECK (source IN ('collection', 'manual', 'post_change', 'rollback')),
    values jsonb NOT NULL,
    checksum text NOT NULL CHECK (checksum ~ '^[0-9a-f]{64}$'),
    field_coverage text[] NOT NULL DEFAULT '{}'::text[],
    missing_fields text[] NOT NULL DEFAULT '{}'::text[],
    observed_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL,
    CHECK (char_length(btrim(platform)) BETWEEN 1 AND 32),
    CHECK (char_length(btrim(resource_kind)) BETWEEN 1 AND 80),
    CHECK (char_length(btrim(form_id)) BETWEEN 1 AND 64),
    CHECK (jsonb_typeof(values) = 'object')
);

CREATE INDEX config_snapshots_target_time_idx
    ON config_snapshots (resource_id, form_id, observed_at DESC, id DESC);

CREATE INDEX config_snapshots_instance_time_idx
    ON config_snapshots (instance_id, observed_at DESC);

CREATE TABLE config_snapshot_diffs (
    id bigserial PRIMARY KEY,
    snapshot_id uuid NOT NULL REFERENCES config_snapshots(id) ON DELETE CASCADE,
    previous_snapshot_id uuid REFERENCES config_snapshots(id) ON DELETE SET NULL,
    field_path text NOT NULL,
    change_type text NOT NULL CHECK (change_type IN ('added', 'changed', 'removed')),
    before_value jsonb NOT NULL,
    after_value jsonb NOT NULL,
    detected_at timestamptz NOT NULL,
    UNIQUE (snapshot_id, field_path),
    CHECK (char_length(btrim(field_path)) BETWEEN 1 AND 128)
);

CREATE INDEX config_snapshot_diffs_snapshot_idx
    ON config_snapshot_diffs (snapshot_id, field_path);

CREATE TABLE desired_state_templates (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    platform text NOT NULL,
    instance_id uuid REFERENCES instances(id) ON DELETE CASCADE,
    resource_kind text NOT NULL,
    form_id text NOT NULL,
    desired_values jsonb NOT NULL,
    severity text NOT NULL DEFAULT 'warning' CHECK (severity IN ('info', 'warning', 'critical')),
    enabled boolean NOT NULL DEFAULT true,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 160),
    CHECK (char_length(btrim(platform)) BETWEEN 1 AND 32),
    CHECK (char_length(btrim(resource_kind)) BETWEEN 1 AND 80),
    CHECK (char_length(btrim(form_id)) BETWEEN 1 AND 64),
    CHECK (jsonb_typeof(desired_values) = 'object'),
    CHECK (char_length(btrim(created_by)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(updated_by)) BETWEEN 1 AND 128)
);

CREATE INDEX desired_state_templates_scope_idx
    ON desired_state_templates (enabled, platform, resource_kind, form_id, instance_id);

CREATE TABLE config_drifts (
    id uuid PRIMARY KEY,
    template_id uuid NOT NULL REFERENCES desired_state_templates(id) ON DELETE CASCADE,
    snapshot_id uuid NOT NULL REFERENCES config_snapshots(id) ON DELETE CASCADE,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    field_path text NOT NULL,
    severity text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    status text NOT NULL CHECK (status IN ('open', 'resolved', 'ignored')),
    expected_value jsonb NOT NULL,
    actual_value jsonb NOT NULL,
    first_detected_at timestamptz NOT NULL,
    last_detected_at timestamptz NOT NULL,
    resolved_at timestamptz,
    updated_at timestamptz NOT NULL,
    UNIQUE (template_id, resource_id, field_path),
    CHECK (char_length(btrim(field_path)) BETWEEN 1 AND 128),
    CHECK (last_detected_at >= first_detected_at),
    CHECK ((status = 'resolved') = (resolved_at IS NOT NULL))
);

CREATE INDEX config_drifts_active_idx
    ON config_drifts (severity, last_detected_at DESC)
    WHERE status = 'open';

CREATE INDEX config_drifts_resource_idx
    ON config_drifts (resource_id, status, field_path);

CREATE TABLE maintenance_windows (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    instance_id uuid REFERENCES instances(id) ON DELETE CASCADE,
    timezone text NOT NULL,
    weekdays smallint[] NOT NULL,
    start_minute smallint NOT NULL CHECK (start_minute BETWEEN 0 AND 1439),
    duration_minutes smallint NOT NULL CHECK (duration_minutes BETWEEN 1 AND 1440),
    enabled boolean NOT NULL DEFAULT true,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 160),
    CHECK (char_length(btrim(timezone)) BETWEEN 1 AND 80),
    CHECK (cardinality(weekdays) BETWEEN 1 AND 7),
    CHECK (char_length(btrim(created_by)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(updated_by)) BETWEEN 1 AND 128)
);

CREATE INDEX maintenance_windows_scope_idx
    ON maintenance_windows (enabled, instance_id, updated_at DESC);

CREATE TABLE runbook_bindings (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    alert_rule_type text NOT NULL,
    platform text NOT NULL,
    resource_kind text NOT NULL,
    action_id text NOT NULL,
    steps jsonb NOT NULL,
    notify_on_failure boolean NOT NULL DEFAULT true,
    enabled boolean NOT NULL DEFAULT true,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 160),
    CHECK (char_length(btrim(alert_rule_type)) BETWEEN 1 AND 80),
    CHECK (char_length(btrim(platform)) BETWEEN 1 AND 32),
    CHECK (char_length(btrim(resource_kind)) BETWEEN 1 AND 80),
    CHECK (char_length(btrim(action_id)) BETWEEN 1 AND 64),
    CHECK (jsonb_typeof(steps) = 'array'),
    CHECK (char_length(btrim(created_by)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(updated_by)) BETWEEN 1 AND 128)
);

CREATE INDEX runbook_bindings_match_idx
    ON runbook_bindings (enabled, alert_rule_type, platform, resource_kind);

CREATE TABLE automation_suggestions (
    id uuid PRIMARY KEY,
    source_type text NOT NULL CHECK (source_type IN ('config_drift', 'alert_runbook')),
    source_id text NOT NULL,
    incident_id uuid REFERENCES alert_incidents(id) ON DELETE SET NULL,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    action_type text NOT NULL CHECK (action_type IN ('resource_form', 'resource_action')),
    form_id text,
    action_id text,
    title text NOT NULL,
    reason text NOT NULL,
    proposed_values jsonb NOT NULL DEFAULT '{}'::jsonb,
    confidence text NOT NULL CHECK (confidence IN ('exact', 'high', 'medium', 'low')),
    status text NOT NULL CHECK (status IN ('suggested', 'submitted', 'dismissed', 'expired')),
    change_id uuid,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (char_length(btrim(source_id)) BETWEEN 1 AND 128),
    CHECK ((action_type = 'resource_form' AND form_id IS NOT NULL AND action_id IS NULL) OR
           (action_type = 'resource_action' AND action_id IS NOT NULL AND form_id IS NULL)),
    CHECK (form_id IS NULL OR char_length(btrim(form_id)) BETWEEN 1 AND 64),
    CHECK (action_id IS NULL OR char_length(btrim(action_id)) BETWEEN 1 AND 64),
    CHECK (char_length(btrim(title)) BETWEEN 1 AND 240),
    CHECK (char_length(btrim(reason)) BETWEEN 1 AND 2000),
    CHECK (jsonb_typeof(proposed_values) = 'object')
);

CREATE UNIQUE INDEX automation_suggestions_source_action_idx
    ON automation_suggestions (
        source_type, source_id, resource_id, action_type,
        COALESCE(form_id, ''), COALESCE(action_id, '')
    );

CREATE INDEX automation_suggestions_queue_idx
    ON automation_suggestions (status, updated_at DESC);

CREATE TABLE governance_changes (
    id uuid PRIMARY KEY,
    suggestion_id uuid REFERENCES automation_suggestions(id) ON DELETE SET NULL,
    incident_id uuid REFERENCES alert_incidents(id) ON DELETE SET NULL,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    action_type text NOT NULL CHECK (action_type IN ('resource_form', 'resource_action')),
    form_id text,
    action_id text,
    action_label text NOT NULL,
    expected_revision text,
    values jsonb NOT NULL DEFAULT '{}'::jsonb,
    before_values jsonb NOT NULL DEFAULT '{}'::jsonb,
    after_values jsonb NOT NULL DEFAULT '{}'::jsonb,
    rollback_values jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL CHECK (status IN (
        'pending_approval', 'approved', 'scheduled', 'executing', 'succeeded',
        'failed', 'rollback_pending', 'rolled_back', 'rollback_failed', 'rejected', 'canceled'
    )),
    scheduled_for timestamptz,
    maintenance_window_id uuid REFERENCES maintenance_windows(id) ON DELETE SET NULL,
    auto_rollback boolean NOT NULL DEFAULT false,
    requested_by text NOT NULL,
    approved_by text,
    rejected_by text,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    lease_owner text,
    lease_until timestamptz,
    error_code text,
    error_message text,
    result jsonb NOT NULL DEFAULT '{}'::jsonb,
    requested_at timestamptz NOT NULL,
    decided_at timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    updated_at timestamptz NOT NULL,
    CHECK ((action_type = 'resource_form' AND form_id IS NOT NULL AND action_id IS NULL AND expected_revision IS NOT NULL) OR
           (action_type = 'resource_action' AND action_id IS NOT NULL AND form_id IS NULL AND expected_revision IS NULL)),
    CHECK (jsonb_typeof(values) = 'object'),
    CHECK (jsonb_typeof(before_values) = 'object'),
    CHECK (jsonb_typeof(after_values) = 'object'),
    CHECK (jsonb_typeof(rollback_values) = 'object'),
    CHECK (jsonb_typeof(result) = 'object'),
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    CHECK (char_length(btrim(action_label)) BETWEEN 1 AND 200),
    CHECK (char_length(btrim(requested_by)) BETWEEN 1 AND 128),
    CHECK (approved_by IS NULL OR char_length(btrim(approved_by)) BETWEEN 1 AND 128),
    CHECK (rejected_by IS NULL OR char_length(btrim(rejected_by)) BETWEEN 1 AND 128),
    CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 128)
);

ALTER TABLE automation_suggestions
    ADD CONSTRAINT automation_suggestions_change_fk
    FOREIGN KEY (change_id) REFERENCES governance_changes(id) ON DELETE SET NULL;

CREATE UNIQUE INDEX governance_changes_open_suggestion_idx
    ON governance_changes (suggestion_id)
    WHERE suggestion_id IS NOT NULL AND status NOT IN ('rejected', 'canceled');

CREATE INDEX governance_changes_due_idx
    ON governance_changes (COALESCE(scheduled_for, requested_at), requested_at, id)
    WHERE status IN ('approved', 'scheduled', 'rollback_pending');

CREATE INDEX governance_changes_status_time_idx
    ON governance_changes (status, requested_at DESC);

CREATE TABLE governance_change_events (
    id bigserial PRIMARY KEY,
    change_id uuid NOT NULL REFERENCES governance_changes(id) ON DELETE CASCADE,
    event_type text NOT NULL,
    actor text NOT NULL,
    message text NOT NULL,
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL,
    CHECK (char_length(btrim(event_type)) BETWEEN 1 AND 64),
    CHECK (char_length(btrim(actor)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(message)) BETWEEN 1 AND 1000),
    CHECK (jsonb_typeof(details) = 'object')
);

CREATE INDEX governance_change_events_change_time_idx
    ON governance_change_events (change_id, occurred_at, id);

ALTER TABLE notification_deliveries
    DROP CONSTRAINT IF EXISTS notification_deliveries_event_type_check;

ALTER TABLE notification_deliveries
    ADD CONSTRAINT notification_deliveries_event_type_check
    CHECK (event_type IN ('opened', 'resolved', 'test', 'automation_failed'));

INSERT INTO runbook_bindings (
    id, name, alert_rule_type, platform, resource_kind, action_id, steps,
    notify_on_failure, enabled, created_by, updated_by, created_at, updated_at
)
VALUES (
    '00000000-0000-4000-9000-000000001701',
    'Sub2API 账号不可调度恢复',
    'resource_unavailable',
    'sub2api',
    'account',
    'recover_state',
    '[{"order":1,"label":"刷新账号运行态","action":"recover_state"},{"order":2,"label":"失败后通知人工","action":"notify_on_failure"}]'::jsonb,
    true,
    true,
    'system',
    'system',
    now(),
    now()
)
ON CONFLICT (id) DO NOTHING;
