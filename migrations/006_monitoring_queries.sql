CREATE INDEX usage_buckets_time_instance_idx
    ON usage_buckets (bucket_start DESC, instance_id);

CREATE INDEX external_resources_active_name_idx
    ON external_resources (lower(display_name), external_id, id)
    WHERE deleted_at IS NULL;
