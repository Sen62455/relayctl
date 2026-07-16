CREATE TABLE management_operations (
    id uuid PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    actor text NOT NULL,
    action text NOT NULL,
    action_label text NOT NULL,
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    http_status integer,
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    error_code text,
    result jsonb NOT NULL DEFAULT '{}'::jsonb,
    CHECK (char_length(btrim(actor)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(action)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(action_label)) BETWEEN 1 AND 200),
    CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 128),
    CHECK (http_status IS NULL OR http_status BETWEEN 100 AND 599),
    CHECK (finished_at IS NULL OR finished_at >= started_at),
    CHECK (jsonb_typeof(result) = 'object'),
    CHECK (
        (status = 'running' AND finished_at IS NULL AND http_status IS NULL AND error_code IS NULL) OR
        (status IN ('succeeded', 'failed') AND finished_at IS NOT NULL)
    )
);

CREATE INDEX management_operations_resource_started_idx
    ON management_operations (resource_id, started_at DESC);

CREATE INDEX management_operations_instance_started_idx
    ON management_operations (instance_id, started_at DESC);

CREATE UNIQUE INDEX management_operations_resource_running_idx
    ON management_operations (resource_id)
    WHERE status = 'running';
