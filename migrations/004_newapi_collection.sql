ALTER TABLE usage_buckets
    ADD COLUMN total_tokens bigint;

INSERT INTO collector_states (instance_id, stream, next_run_at)
SELECT instances.id, streams.stream, now()
FROM instances
CROSS JOIN (VALUES ('resources'), ('usage')) AS streams(stream)
WHERE instances.kind = 'newapi'
ON CONFLICT (instance_id, stream) DO NOTHING;
