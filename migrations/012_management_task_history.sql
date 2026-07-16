ALTER TABLE management_task_items
    ADD COLUMN resource_snapshot_id uuid,
    ADD COLUMN resource_name text,
    ADD COLUMN instance_snapshot_id uuid,
    ADD COLUMN instance_name text,
    ADD COLUMN platform text,
    ADD COLUMN resource_kind text;

UPDATE management_task_items item
SET resource_snapshot_id = resource.id,
    resource_name = resource.display_name,
    instance_snapshot_id = instance.id,
    instance_name = instance.name,
    platform = instance.kind,
    resource_kind = resource.kind
FROM external_resources resource
JOIN instances instance ON instance.id = resource.instance_id
WHERE resource.id = item.resource_id;

ALTER TABLE management_task_items
    ALTER COLUMN resource_snapshot_id SET NOT NULL,
    ALTER COLUMN resource_name SET NOT NULL,
    ALTER COLUMN instance_snapshot_id SET NOT NULL,
    ALTER COLUMN instance_name SET NOT NULL,
    ALTER COLUMN platform SET NOT NULL,
    ALTER COLUMN resource_kind SET NOT NULL,
    ALTER COLUMN resource_id DROP NOT NULL,
    DROP CONSTRAINT management_task_items_resource_id_fkey,
    ADD CONSTRAINT management_task_items_resource_id_fkey
        FOREIGN KEY (resource_id) REFERENCES external_resources(id) ON DELETE SET NULL,
    ADD CONSTRAINT management_task_items_resource_name_check
        CHECK (char_length(btrim(resource_name)) BETWEEN 1 AND 500),
    ADD CONSTRAINT management_task_items_instance_name_check
        CHECK (char_length(btrim(instance_name)) BETWEEN 1 AND 200),
    ADD CONSTRAINT management_task_items_platform_check
        CHECK (char_length(btrim(platform)) BETWEEN 1 AND 64),
    ADD CONSTRAINT management_task_items_resource_kind_check
        CHECK (char_length(btrim(resource_kind)) BETWEEN 1 AND 128);

ALTER TABLE management_tasks
    DROP CONSTRAINT management_tasks_status_check,
    DROP CONSTRAINT management_tasks_check3,
    ADD CONSTRAINT management_tasks_status_check
        CHECK (status IN ('queued', 'running', 'cancel_requested', 'succeeded', 'partial', 'failed', 'canceled')),
    ADD CONSTRAINT management_tasks_check3 CHECK (
        (status IN ('queued', 'running', 'cancel_requested') AND finished_at IS NULL) OR
        (status IN ('succeeded', 'partial', 'failed', 'canceled') AND finished_at IS NOT NULL)
    );

CREATE INDEX management_tasks_cancel_recovery_idx
    ON management_tasks (lease_until, id)
    WHERE status = 'cancel_requested';
