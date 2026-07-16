CREATE INDEX usage_buckets_breakdown_time_instance_idx
    ON usage_buckets (bucket_start DESC, instance_id, bucket_end)
    WHERE source_stream IN ('usage_dimensions', 'cliproxyapi_api_key_usage');
