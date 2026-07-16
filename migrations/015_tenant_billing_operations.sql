ALTER TABLE request_observations
    ADD COLUMN tenant_key text,
    ADD COLUMN credential_key text,
    ADD COLUMN charge_microunits numeric(30, 0),
    ADD COLUMN cost_microunits numeric(30, 0),
    ADD COLUMN currency text,
    ADD CONSTRAINT request_observations_tenant_key_check
        CHECK (tenant_key IS NULL OR char_length(btrim(tenant_key)) BETWEEN 1 AND 128),
    ADD CONSTRAINT request_observations_credential_key_check
        CHECK (credential_key IS NULL OR char_length(btrim(credential_key)) BETWEEN 1 AND 128),
    ADD CONSTRAINT request_observations_charge_check
        CHECK (charge_microunits IS NULL OR charge_microunits >= 0),
    ADD CONSTRAINT request_observations_cost_check
        CHECK (cost_microunits IS NULL OR cost_microunits >= 0),
    ADD CONSTRAINT request_observations_currency_check
        CHECK (currency IS NULL OR char_length(btrim(currency)) BETWEEN 1 AND 16);

CREATE INDEX request_observations_tenant_time_idx
    ON request_observations (instance_id, tenant_key, occurred_at DESC)
    WHERE tenant_key IS NOT NULL;

CREATE INDEX request_observations_credential_time_idx
    ON request_observations (instance_id, credential_key, occurred_at DESC)
    WHERE credential_key IS NOT NULL;

ALTER TABLE usage_buckets
    ADD COLUMN tenant_key text,
    ADD COLUMN credential_key text,
    ADD COLUMN charge_microunits numeric(30, 0),
    ADD CONSTRAINT usage_buckets_tenant_key_check
        CHECK (tenant_key IS NULL OR char_length(btrim(tenant_key)) BETWEEN 1 AND 128),
    ADD CONSTRAINT usage_buckets_credential_key_check
        CHECK (credential_key IS NULL OR char_length(btrim(credential_key)) BETWEEN 1 AND 128),
    ADD CONSTRAINT usage_buckets_charge_check
        CHECK (charge_microunits IS NULL OR charge_microunits >= 0);

CREATE INDEX usage_buckets_tenant_time_idx
    ON usage_buckets (instance_id, tenant_key, bucket_start DESC)
    WHERE tenant_key IS NOT NULL;

CREATE INDEX usage_buckets_credential_time_idx
    ON usage_buckets (instance_id, credential_key, bucket_start DESC)
    WHERE credential_key IS NOT NULL;

CREATE TABLE management_approvals (
    id uuid PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    form_id text NOT NULL,
    form_label text NOT NULL,
    resource_name text NOT NULL,
    requested_by text NOT NULL,
    decided_by text,
    status text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'executing', 'succeeded', 'failed')),
    expected_revision text NOT NULL,
    values jsonb NOT NULL,
    preview jsonb NOT NULL,
    result jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_code text,
    error_message text,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    requested_at timestamptz NOT NULL,
    decided_at timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    CHECK (char_length(btrim(form_id)) BETWEEN 1 AND 64),
    CHECK (char_length(btrim(form_label)) BETWEEN 1 AND 200),
    CHECK (char_length(btrim(resource_name)) BETWEEN 1 AND 500),
    CHECK (char_length(btrim(requested_by)) BETWEEN 1 AND 128),
    CHECK (decided_by IS NULL OR char_length(btrim(decided_by)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(expected_revision)) BETWEEN 1 AND 128),
    CHECK (jsonb_typeof(values) = 'object'),
    CHECK (jsonb_typeof(preview) = 'object'),
    CHECK (jsonb_typeof(result) = 'object'),
    CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 128),
    CHECK (decided_at IS NULL OR decided_at >= requested_at),
    CHECK (started_at IS NULL OR started_at >= requested_at),
    CHECK (finished_at IS NULL OR finished_at >= COALESCE(started_at, requested_at)),
    CHECK (
        (status = 'pending' AND decided_at IS NULL AND started_at IS NULL AND finished_at IS NULL) OR
        (status IN ('approved', 'rejected') AND decided_at IS NOT NULL AND started_at IS NULL AND finished_at IS NULL) OR
        (status = 'executing' AND decided_at IS NOT NULL AND started_at IS NOT NULL AND finished_at IS NULL) OR
        (status IN ('succeeded', 'failed') AND decided_at IS NOT NULL AND started_at IS NOT NULL AND finished_at IS NOT NULL)
    )
);

CREATE INDEX management_approvals_status_requested_idx
    ON management_approvals (status, requested_at DESC);

CREATE INDEX management_approvals_resource_requested_idx
    ON management_approvals (resource_id, requested_at DESC);

CREATE UNIQUE INDEX management_approvals_resource_form_open_idx
    ON management_approvals (resource_id, form_id)
    WHERE status IN ('pending', 'approved', 'executing');

CREATE TABLE management_approval_events (
    id bigserial PRIMARY KEY,
    approval_id uuid NOT NULL REFERENCES management_approvals(id) ON DELETE CASCADE,
    event_type text NOT NULL CHECK (event_type IN ('requested', 'approved', 'rejected', 'executing', 'succeeded', 'failed')),
    actor text NOT NULL,
    message text,
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL,
    CHECK (char_length(btrim(actor)) BETWEEN 1 AND 128),
    CHECK (jsonb_typeof(details) = 'object')
);

CREATE INDEX management_approval_events_approval_time_idx
    ON management_approval_events (approval_id, occurred_at, id);

CREATE TABLE tenant_budgets (
    resource_id uuid PRIMARY KEY REFERENCES external_resources(id) ON DELETE CASCADE,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    tenant_external_id text NOT NULL,
    amount_microunits numeric(30, 0) NOT NULL CHECK (amount_microunits > 0),
    currency text NOT NULL,
    period text NOT NULL CHECK (period IN ('weekly', 'monthly', 'rolling_30d')),
    warning_percent numeric(5, 2) NOT NULL DEFAULT 80 CHECK (warning_percent > 0 AND warning_percent <= 100),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_by text NOT NULL,
    updated_at timestamptz NOT NULL,
    UNIQUE (instance_id, tenant_external_id),
    CHECK (char_length(btrim(tenant_external_id)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(currency)) BETWEEN 1 AND 16),
    CHECK (char_length(btrim(updated_by)) BETWEEN 1 AND 128)
);

CREATE INDEX tenant_budgets_instance_idx
    ON tenant_budgets (instance_id, tenant_external_id);
