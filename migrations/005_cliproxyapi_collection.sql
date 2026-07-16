INSERT INTO collector_states (instance_id, stream, next_run_at)
SELECT instances.id, streams.stream, now()
FROM instances
CROSS JOIN (VALUES ('resources'), ('usage')) AS streams(stream)
WHERE instances.kind = 'cliproxyapi'
ON CONFLICT (instance_id, stream) DO NOTHING;
