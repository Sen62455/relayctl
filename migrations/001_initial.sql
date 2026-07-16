CREATE TABLE workspaces (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO workspaces (id, name)
VALUES ('00000000-0000-0000-0000-000000000001', 'Default')
ON CONFLICT (id) DO NOTHING;

CREATE TABLE instances (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL
        DEFAULT '00000000-0000-0000-0000-000000000001'::uuid
        REFERENCES workspaces(id) ON DELETE RESTRICT,
    kind text NOT NULL CHECK (kind IN ('cliproxyapi', 'cpamp', 'sub2api', 'newapi')),
    name text NOT NULL,
    base_url text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    verify_tls boolean NOT NULL DEFAULT true,
    timeout_ms integer NOT NULL DEFAULT 8000 CHECK (timeout_ms BETWEEN 1000 AND 60000),
    collection_interval_seconds integer NOT NULL DEFAULT 60 CHECK (collection_interval_seconds BETWEEN 30 AND 86400),
    measurement_layer text NOT NULL CHECK (measurement_layer IN ('edge', 'upstream')),
    config_revision bigint NOT NULL DEFAULT 1 CHECK (config_revision > 0),
    config jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown', 'healthy', 'degraded', 'down')),
    latency_ms integer,
    version text,
    last_seen_at timestamptz,
    last_error_code text,
    last_error_text text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, kind, base_url),
    CHECK (
        (kind = 'newapi' AND measurement_layer = 'edge') OR
        (kind IN ('cliproxyapi', 'cpamp', 'sub2api') AND measurement_layer = 'upstream')
    )
);

CREATE TABLE instance_credentials (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    instance_id uuid NOT NULL UNIQUE REFERENCES instances(id) ON DELETE CASCADE,
    ciphertext bytea NOT NULL,
    data_nonce bytea NOT NULL,
    wrapped_dek bytea NOT NULL,
    wrap_nonce bytea NOT NULL,
    key_version integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    rotated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (octet_length(ciphertext) >= 16),
    CHECK (octet_length(data_nonce) = 12),
    CHECK (octet_length(wrapped_dek) = 48),
    CHECK (octet_length(wrap_nonce) = 12),
    CHECK (key_version > 0)
);

CREATE TABLE instance_capabilities (
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    capability text NOT NULL,
    state text NOT NULL CHECK (state IN ('supported', 'missing', 'denied', 'blocked', 'unknown')),
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    probed_at timestamptz NOT NULL,
    PRIMARY KEY (instance_id, capability)
);

CREATE TABLE external_resources (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    kind text NOT NULL,
    external_id text NOT NULL,
    display_name text NOT NULL DEFAULT '',
    status text,
    attributes jsonb NOT NULL DEFAULT '{}'::jsonb,
    first_seen_at timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    deleted_at timestamptz,
    UNIQUE (instance_id, kind, external_id)
);

CREATE TABLE collection_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    stream text NOT NULL,
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'partial', 'not_modified')),
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    http_status integer,
    rows_written integer NOT NULL DEFAULT 0,
    cursor_before jsonb,
    cursor_after jsonb,
    error_code text,
    error_text text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX collection_runs_instance_stream_started_idx
    ON collection_runs (instance_id, stream, started_at DESC);

CREATE TABLE health_observations (
    id bigserial PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    observed_at timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('unknown', 'healthy', 'degraded', 'down')),
    reachable boolean,
    authenticated boolean,
    compliance_required boolean,
    latency_ms integer,
    version text,
    contract_fingerprint text,
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    collection_run_id uuid REFERENCES collection_runs(id) ON DELETE SET NULL
);

CREATE INDEX health_observations_instance_time_idx
    ON health_observations (instance_id, observed_at DESC);

CREATE INDEX health_observations_collection_run_idx
    ON health_observations (collection_run_id);

CREATE TABLE usage_buckets (
    id bigserial PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    measurement_layer text NOT NULL CHECK (measurement_layer IN ('edge', 'upstream')),
    source_stream text NOT NULL,
    source_key text NOT NULL,
    bucket_start timestamptz NOT NULL,
    bucket_end timestamptz NOT NULL,
    model text,
    resource_id uuid REFERENCES external_resources(id) ON DELETE SET NULL,
    requests bigint,
    attempts bigint,
    successes bigint,
    errors bigint,
    input_tokens bigint,
    output_tokens bigint,
    cached_tokens bigint,
    cost_microunits numeric(30, 0),
    currency text,
    source_native_units jsonb NOT NULL DEFAULT '{}'::jsonb,
    available_metrics text[] NOT NULL DEFAULT '{}'::text[],
    quality_flags jsonb NOT NULL DEFAULT '{}'::jsonb,
    dimensions jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instance_id, source_stream, source_key)
);

CREATE INDEX usage_buckets_layer_time_idx
    ON usage_buckets (measurement_layer, bucket_start DESC);

CREATE INDEX usage_buckets_resource_idx
    ON usage_buckets (resource_id);

CREATE TABLE counter_samples (
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    stream text NOT NULL,
    metric text NOT NULL,
    dimensions_hash bytea NOT NULL,
    observed_at timestamptz NOT NULL,
    value numeric NOT NULL,
    dimensions jsonb NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (instance_id, stream, metric, dimensions_hash, observed_at)
);

CREATE TABLE collector_states (
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    stream text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    cursor jsonb NOT NULL DEFAULT '{}'::jsonb,
    etag text,
    next_run_at timestamptz NOT NULL DEFAULT now(),
    lease_owner text,
    lease_until timestamptz,
    last_success_at timestamptz,
    failure_count integer NOT NULL DEFAULT 0,
    last_error_code text,
    last_error_text text,
    credential_revision bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (instance_id, stream),
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    CHECK (failure_count >= 0),
    CHECK (credential_revision >= 0)
);

CREATE INDEX collector_states_due_idx
    ON collector_states (next_run_at)
    WHERE enabled = true;

CREATE TABLE instance_relationships (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    target_instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    relationship text NOT NULL CHECK (relationship IN ('manages', 'routes_to')),
    source_resource_id uuid REFERENCES external_resources(id) ON DELETE CASCADE,
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (source_instance_id, target_instance_id, relationship, source_resource_id),
    CHECK (source_instance_id <> target_instance_id)
);

CREATE INDEX instance_relationships_target_idx
    ON instance_relationships (target_instance_id);

CREATE INDEX instance_relationships_source_resource_idx
    ON instance_relationships (source_resource_id);
