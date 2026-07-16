CREATE FUNCTION relayctl_add_bigint_arrays(left_values bigint[], right_values bigint[])
RETURNS bigint[]
LANGUAGE sql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog
AS $$
    SELECT ARRAY(
        SELECT left_values[index] + right_values[index]
        FROM generate_subscripts(left_values, 1) AS indexes(index)
        ORDER BY index
    )
$$;

CREATE FUNCTION relayctl_histogram_percentile(histogram_values bigint[], quantile double precision)
RETURNS bigint
LANGUAGE plpgsql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog
AS $$
DECLARE
    upper_bounds constant bigint[] := ARRAY[
        9, 24, 49, 99, 199, 299, 499, 749,
        999, 1499, 1999, 2999, 4999, 7499, 9999, 14999,
        29999, 59999, 119999, 299999, 599999, 1199999, 3599999, 3600000
    ];
    samples bigint := 0;
    target bigint;
    cumulative bigint := 0;
    bucket integer;
BEGIN
    IF quantile <= 0 OR quantile > 1 OR cardinality(histogram_values) <> cardinality(upper_bounds) THEN
        RETURN NULL;
    END IF;
    SELECT COALESCE(sum(value), 0) INTO samples FROM unnest(histogram_values) AS counts(value);
    IF samples = 0 THEN
        RETURN NULL;
    END IF;
    target := ceil(samples::numeric * quantile::numeric)::bigint;
    FOR bucket IN 1..cardinality(histogram_values) LOOP
        cumulative := cumulative + histogram_values[bucket];
        IF cumulative >= target THEN
            RETURN upper_bounds[bucket];
        END IF;
    END LOOP;
    RETURN upper_bounds[cardinality(upper_bounds)];
END
$$;

ALTER TABLE request_rollups_hourly
    ADD COLUMN latency_histogram bigint[],
    ADD COLUMN error_class_counts bigint[];

-- Migration 019 retained only P50/P95/P99. Reconstruct a bounded legacy
-- distribution so those rows remain queryable; new rows use the exact bucket
-- counts collected before raw observations are removed.
UPDATE request_rollups_hourly AS rollup
SET latency_histogram = CASE
        WHEN latency_samples = 0 THEN array_fill(0::bigint, ARRAY[24])
        ELSE ARRAY(
            SELECT COALESCE(sum(segment.weight) FILTER (WHERE segment.bucket = bucket.number), 0)::bigint
            FROM generate_series(1, 24) AS bucket(number)
            CROSS JOIN LATERAL (
                VALUES
                    (
                        width_bucket(COALESCE(rollup.p50_latency_ms, 0), ARRAY[
                            0, 10, 25, 50, 100, 200, 300, 500, 750,
                            1000, 1500, 2000, 3000, 5000, 7500, 10000, 15000,
                            30000, 60000, 120000, 300000, 600000, 1200000, 3600000
                        ]::bigint[]),
                        ceil(latency_samples::numeric * 0.50)::bigint
                    ),
                    (
                        width_bucket(COALESCE(rollup.p95_latency_ms, rollup.p50_latency_ms, 0), ARRAY[
                            0, 10, 25, 50, 100, 200, 300, 500, 750,
                            1000, 1500, 2000, 3000, 5000, 7500, 10000, 15000,
                            30000, 60000, 120000, 300000, 600000, 1200000, 3600000
                        ]::bigint[]),
                        ceil(latency_samples::numeric * 0.95)::bigint - ceil(latency_samples::numeric * 0.50)::bigint
                    ),
                    (
                        width_bucket(COALESCE(rollup.p99_latency_ms, rollup.p95_latency_ms, rollup.p50_latency_ms, 0), ARRAY[
                            0, 10, 25, 50, 100, 200, 300, 500, 750,
                            1000, 1500, 2000, 3000, 5000, 7500, 10000, 15000,
                            30000, 60000, 120000, 300000, 600000, 1200000, 3600000
                        ]::bigint[]),
                        ceil(latency_samples::numeric * 0.99)::bigint - ceil(latency_samples::numeric * 0.95)::bigint
                    ),
                    (
                        width_bucket(COALESCE(rollup.p99_latency_ms, rollup.p95_latency_ms, rollup.p50_latency_ms, 0), ARRAY[
                            0, 10, 25, 50, 100, 200, 300, 500, 750,
                            1000, 1500, 2000, 3000, 5000, 7500, 10000, 15000,
                            30000, 60000, 120000, 300000, 600000, 1200000, 3600000
                        ]::bigint[]),
                        latency_samples - ceil(latency_samples::numeric * 0.99)::bigint
                    )
            ) AS segment(bucket, weight)
            GROUP BY bucket.number
            ORDER BY bucket.number
        )
    END,
    error_class_counts = ARRAY[0, 0, 0, 0, 0, 0, 0, errors]::bigint[];

ALTER TABLE request_rollups_hourly
    ALTER COLUMN latency_histogram SET DEFAULT array_fill(0::bigint, ARRAY[24]),
    ALTER COLUMN latency_histogram SET NOT NULL,
    ALTER COLUMN error_class_counts SET DEFAULT array_fill(0::bigint, ARRAY[8]),
    ALTER COLUMN error_class_counts SET NOT NULL,
    ADD CONSTRAINT request_rollups_hourly_latency_histogram_check CHECK (
        cardinality(latency_histogram) = 24
        AND array_position(latency_histogram, NULL) IS NULL
        AND 0 <= ALL (latency_histogram)
    ),
    ADD CONSTRAINT request_rollups_hourly_error_class_counts_check CHECK (
        cardinality(error_class_counts) = 8
        AND array_position(error_class_counts, NULL) IS NULL
        AND 0 <= ALL (error_class_counts)
    );
