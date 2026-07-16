INSERT INTO collector_states (instance_id, stream, next_run_at)
SELECT instance.id, stream.name, now()
FROM instances instance
CROSS JOIN (VALUES ('resources'), ('usage')) AS stream(name)
WHERE instance.kind = 'cpamp'
ON CONFLICT (instance_id, stream) DO UPDATE
SET enabled = true,
    next_run_at = LEAST(collector_states.next_run_at, EXCLUDED.next_run_at);

CREATE TABLE management_tasks (
    id uuid PRIMARY KEY,
    actor text NOT NULL,
    action text NOT NULL,
    action_label text NOT NULL,
    status text NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'partial', 'failed', 'canceled')),
    concurrency_limit smallint NOT NULL CHECK (concurrency_limit BETWEEN 1 AND 8),
    created_at timestamptz NOT NULL,
    started_at timestamptz,
    finished_at timestamptz,
    lease_owner text,
    lease_until timestamptz,
    CHECK (char_length(btrim(actor)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(action)) BETWEEN 1 AND 128),
    CHECK (char_length(btrim(action_label)) BETWEEN 1 AND 200),
    CHECK (started_at IS NULL OR started_at >= created_at),
    CHECK (finished_at IS NULL OR finished_at >= COALESCE(started_at, created_at)),
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    CHECK (
        (status IN ('queued', 'running') AND finished_at IS NULL) OR
        (status IN ('succeeded', 'partial', 'failed', 'canceled') AND finished_at IS NOT NULL)
    )
);

CREATE TABLE management_task_items (
    id uuid PRIMARY KEY,
    task_id uuid NOT NULL REFERENCES management_tasks(id) ON DELETE CASCADE,
    resource_id uuid NOT NULL REFERENCES external_resources(id) ON DELETE CASCADE,
    position smallint NOT NULL CHECK (position BETWEEN 0 AND 99),
    status text NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'canceled')),
    attempts smallint NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 100),
    lease_owner text,
    lease_until timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    error_code text,
    UNIQUE (task_id, resource_id),
    UNIQUE (task_id, position),
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    CHECK (error_code IS NULL OR char_length(error_code) BETWEEN 1 AND 128),
    CHECK (
        (status = 'queued' AND finished_at IS NULL AND lease_owner IS NULL) OR
        (status = 'running' AND started_at IS NOT NULL AND finished_at IS NULL AND lease_owner IS NOT NULL) OR
        (status IN ('succeeded', 'failed', 'canceled') AND finished_at IS NOT NULL AND lease_owner IS NULL)
    )
);

CREATE INDEX management_tasks_runnable_idx
    ON management_tasks (created_at, id)
    WHERE status IN ('queued', 'running');

CREATE INDEX management_task_items_task_status_idx
    ON management_task_items (task_id, status, position);

CREATE INDEX management_task_items_resource_idx
    ON management_task_items (resource_id, task_id);

CREATE INDEX management_task_items_lease_idx
    ON management_task_items (lease_until)
    WHERE status = 'running';
