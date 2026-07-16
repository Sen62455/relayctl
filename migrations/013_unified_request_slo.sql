CREATE TABLE request_observations (
    id bigserial PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    source text NOT NULL,
    source_key text NOT NULL,
    occurred_at timestamptz NOT NULL,
    outcome text NOT NULL CHECK (outcome IN ('success', 'error', 'unknown')),
    status_code integer CHECK (status_code IS NULL OR status_code BETWEEN 100 AND 599),
    error_class text NOT NULL CHECK (error_class IN ('none', 'client', 'channel', 'account', 'rate_limit', 'quota', 'model', 'upstream', 'unknown')),
    error_code text,
    classification_confidence text NOT NULL CHECK (classification_confidence IN ('exact', 'high', 'medium', 'low')),
    latency_ms bigint CHECK (latency_ms IS NULL OR latency_ms >= 0),
    ttft_ms bigint CHECK (ttft_ms IS NULL OR ttft_ms >= 0),
    model text,
    channel_key text,
    account_key text,
    group_key text,
    request_fingerprint text CHECK (request_fingerprint IS NULL OR request_fingerprint ~ '^[0-9a-f]{64}$'),
    upstream_fingerprint text CHECK (upstream_fingerprint IS NULL OR upstream_fingerprint ~ '^[0-9a-f]{64}$'),
    input_tokens bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    dimensions jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instance_id, source, source_key)
);

CREATE INDEX request_observations_time_idx
    ON request_observations (occurred_at DESC);

CREATE INDEX request_observations_instance_time_idx
    ON request_observations (instance_id, occurred_at DESC);

CREATE INDEX request_observations_error_time_idx
    ON request_observations (error_class, occurred_at DESC)
    WHERE outcome = 'error';

CREATE INDEX request_observations_request_fingerprint_idx
    ON request_observations (request_fingerprint, occurred_at DESC)
    WHERE request_fingerprint IS NOT NULL;

CREATE INDEX request_observations_upstream_fingerprint_idx
    ON request_observations (upstream_fingerprint, occurred_at DESC)
    WHERE upstream_fingerprint IS NOT NULL;

CREATE INDEX request_observations_model_time_idx
    ON request_observations (model, occurred_at DESC)
    WHERE model IS NOT NULL;

CREATE TABLE slo_policies (
    id text PRIMARY KEY,
    name text NOT NULL,
    target_percent numeric(7, 4) NOT NULL CHECK (target_percent > 0 AND target_percent < 100),
    latency_objective_ms bigint NOT NULL CHECK (latency_objective_ms > 0),
    window_days integer NOT NULL CHECK (window_days BETWEEN 1 AND 90),
    provisional boolean NOT NULL DEFAULT true,
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO slo_policies (
    id, name, target_percent, latency_objective_ms, window_days, provisional
) VALUES (
    'global', '统一请求可用性 SLO', 99.0000, 3000, 30, true
) ON CONFLICT (id) DO NOTHING;

INSERT INTO collector_states (instance_id, stream, next_run_at)
SELECT id, 'requests', now()
FROM instances
WHERE kind IN ('cliproxyapi', 'sub2api', 'newapi')
ON CONFLICT (instance_id, stream) DO NOTHING;
