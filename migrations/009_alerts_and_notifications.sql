CREATE TABLE alert_rules (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    rule_type text NOT NULL CHECK (rule_type IN (
        'instance_down',
        'collector_stale',
        'resource_unavailable',
        'collection_failures',
        'usage_threshold',
        'cost_budget'
    )),
    severity text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    enabled boolean NOT NULL DEFAULT true,
    builtin boolean NOT NULL DEFAULT false,
    instance_id uuid REFERENCES instances(id) ON DELETE SET NULL,
    stream text CHECK (stream IS NULL OR stream IN ('health', 'resources', 'usage')),
    resource_kind text,
    metric text,
    threshold double precision NOT NULL DEFAULT 0 CHECK (threshold >= 0),
    window_seconds integer NOT NULL DEFAULT 0 CHECK (window_seconds >= 0),
    consecutive_failures integer NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0),
    stale_after_seconds integer NOT NULL DEFAULT 0 CHECK (stale_after_seconds >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 160),
    CHECK (resource_kind IS NULL OR char_length(resource_kind) BETWEEN 1 AND 80),
    CHECK (metric IS NULL OR char_length(metric) BETWEEN 1 AND 80)
);

CREATE INDEX alert_rules_active_type_idx
    ON alert_rules (rule_type, enabled)
    WHERE deleted_at IS NULL;

CREATE TABLE alert_incidents (
    id uuid PRIMARY KEY,
    rule_id uuid NOT NULL REFERENCES alert_rules(id) ON DELETE RESTRICT,
    fingerprint text NOT NULL,
    severity text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    status text NOT NULL CHECK (status IN ('open', 'acknowledged', 'silenced', 'resolved')),
    title text NOT NULL,
    detail text NOT NULL,
    instance_id uuid REFERENCES instances(id) ON DELETE SET NULL,
    resource_kind text,
    value double precision NOT NULL DEFAULT 0,
    threshold double precision NOT NULL DEFAULT 0,
    context jsonb NOT NULL DEFAULT '{}'::jsonb,
    first_triggered_at timestamptz NOT NULL,
    last_triggered_at timestamptz NOT NULL,
    occurrence_count integer NOT NULL DEFAULT 1 CHECK (occurrence_count > 0),
    acknowledged_at timestamptz,
    acknowledged_by text,
    silenced_until timestamptz,
    silenced_by text,
    resolved_at timestamptz,
    updated_at timestamptz NOT NULL,
    CHECK (char_length(fingerprint) BETWEEN 1 AND 512),
    CHECK (char_length(btrim(title)) BETWEEN 1 AND 240),
    CHECK (char_length(detail) BETWEEN 1 AND 4000),
    CHECK (jsonb_typeof(context) = 'object'),
    CHECK ((status = 'resolved') = (resolved_at IS NOT NULL)),
    CHECK (last_triggered_at >= first_triggered_at)
);

CREATE UNIQUE INDEX alert_incidents_active_fingerprint_idx
    ON alert_incidents (fingerprint)
    WHERE resolved_at IS NULL;

CREATE INDEX alert_incidents_status_updated_idx
    ON alert_incidents (status, updated_at DESC);

CREATE INDEX alert_incidents_rule_updated_idx
    ON alert_incidents (rule_id, updated_at DESC);

CREATE TABLE alert_timeline_events (
    id bigserial PRIMARY KEY,
    incident_id uuid NOT NULL REFERENCES alert_incidents(id) ON DELETE CASCADE,
    event_type text NOT NULL CHECK (event_type IN (
        'opened',
        'repeated',
        'acknowledged',
        'silenced',
        'unsilenced',
        'resolved',
        'notification_delivered',
        'notification_failed'
    )),
    actor text NOT NULL,
    message text NOT NULL,
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL,
    CHECK (char_length(btrim(actor)) BETWEEN 1 AND 128),
    CHECK (char_length(message) BETWEEN 1 AND 1000),
    CHECK (jsonb_typeof(details) = 'object')
);

CREATE INDEX alert_timeline_incident_time_idx
    ON alert_timeline_events (incident_id, occurred_at DESC, id DESC);

CREATE TABLE notification_channels (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    channel_type text NOT NULL CHECK (channel_type IN ('webhook', 'telegram', 'email')),
    enabled boolean NOT NULL DEFAULT true,
    target text NOT NULL,
    ciphertext bytea NOT NULL,
    data_nonce bytea NOT NULL,
    wrapped_dek bytea NOT NULL,
    wrap_nonce bytea NOT NULL,
    key_version integer NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    deleted_at timestamptz,
    CHECK (char_length(btrim(name)) BETWEEN 1 AND 160),
    CHECK (char_length(target) BETWEEN 1 AND 500),
    CHECK (octet_length(ciphertext) >= 16),
    CHECK (octet_length(data_nonce) = 12),
    CHECK (octet_length(wrapped_dek) = 48),
    CHECK (octet_length(wrap_nonce) = 12),
    CHECK (key_version > 0)
);

CREATE INDEX notification_channels_active_idx
    ON notification_channels (enabled, channel_type)
    WHERE deleted_at IS NULL;

CREATE TABLE notification_deliveries (
    id uuid PRIMARY KEY,
    incident_id uuid REFERENCES alert_incidents(id) ON DELETE CASCADE,
    channel_id uuid NOT NULL REFERENCES notification_channels(id) ON DELETE RESTRICT,
    event_type text NOT NULL CHECK (event_type IN ('opened', 'resolved', 'test')),
    status text NOT NULL CHECK (status IN ('pending', 'sending', 'delivered', 'failed')),
    attempt_count integer NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at timestamptz NOT NULL,
    lease_owner text,
    lease_until timestamptz,
    last_attempt_at timestamptz,
    delivered_at timestamptz,
    response_status integer,
    error_code text,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    CHECK (response_status IS NULL OR response_status BETWEEN 100 AND 599),
    CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 128),
    CHECK (status <> 'delivered' OR delivered_at IS NOT NULL)
);

CREATE INDEX notification_deliveries_due_idx
    ON notification_deliveries (next_attempt_at, created_at)
    WHERE status = 'pending';

CREATE INDEX notification_deliveries_incident_idx
    ON notification_deliveries (incident_id, created_at DESC);

INSERT INTO alert_rules (
    id, name, rule_type, severity, enabled, builtin, threshold,
    window_seconds, consecutive_failures, stale_after_seconds
)
VALUES
    ('00000000-0000-4000-9000-000000000901', '实例离线', 'instance_down', 'critical', true, true, 0, 0, 0, 0),
    ('00000000-0000-4000-9000-000000000902', '采集数据陈旧', 'collector_stale', 'warning', true, true, 0, 0, 0, 900),
    ('00000000-0000-4000-9000-000000000903', '资源不可用', 'resource_unavailable', 'warning', true, true, 1, 0, 0, 0),
    ('00000000-0000-4000-9000-000000000904', '连续采集失败', 'collection_failures', 'critical', true, true, 0, 0, 3, 0),
    ('00000000-0000-4000-9000-000000000905', '每日用量阈值', 'usage_threshold', 'warning', false, true, 1000000, 86400, 0, 0),
    ('00000000-0000-4000-9000-000000000906', '月度成本预算', 'cost_budget', 'critical', false, true, 100, 2592000, 0, 0)
ON CONFLICT (id) DO NOTHING;
