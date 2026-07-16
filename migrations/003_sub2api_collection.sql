CREATE INDEX external_resources_active_list_idx
    ON external_resources (instance_id, kind, display_name, id)
    WHERE deleted_at IS NULL;

CREATE INDEX usage_buckets_instance_layer_time_idx
    ON usage_buckets (instance_id, measurement_layer, bucket_start DESC);

INSERT INTO collector_states (instance_id, stream, next_run_at)
SELECT instances.id, streams.stream, now()
FROM instances
CROSS JOIN (VALUES ('resources'), ('usage')) AS streams(stream)
WHERE instances.kind = 'sub2api'
ON CONFLICT (instance_id, stream) DO NOTHING;
