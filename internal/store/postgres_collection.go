package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (p *Postgres) ClaimCollectionJobs(ctx context.Context, worker string, limit int, lease time.Duration) ([]domain.CollectionJob, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("claim collection jobs")
	}
	if limit <= 0 {
		return []domain.CollectionJob{}, nil
	}
	leaseSeconds := durationSeconds(lease)
	rows, err := p.pool.Query(ctx, `
		WITH due AS MATERIALIZED (
			SELECT cs.instance_id, cs.stream, i.config_revision
			FROM collector_states cs
			JOIN instances i ON i.id = cs.instance_id
			WHERE cs.enabled
			  AND i.enabled
			  AND cs.next_run_at <= now()
			  AND (cs.lease_until IS NULL OR cs.lease_until <= now())
			ORDER BY cs.next_run_at, cs.instance_id, cs.stream
			LIMIT $2
			FOR UPDATE OF cs SKIP LOCKED
		)
		UPDATE collector_states cs
		SET lease_owner = concat($1::text, ':', gen_random_uuid()::text),
			lease_until = now() + make_interval(secs => $3)
		FROM due
		WHERE cs.instance_id = due.instance_id
		  AND cs.stream = due.stream
		RETURNING cs.instance_id::text, cs.stream, due.config_revision,
			cs.lease_owner, cs.lease_until, cs.cursor, COALESCE(cs.etag, '')`,
		worker,
		limit,
		leaseSeconds,
	)
	if err != nil {
		return nil, postgresError("claim collection jobs", err)
	}
	defer rows.Close()

	jobs := make([]domain.CollectionJob, 0, limit)
	for rows.Next() {
		var job domain.CollectionJob
		var leaseUntil pgtype.Timestamptz
		if err := rows.Scan(
			&job.InstanceID,
			&job.Stream,
			&job.ExpectedConfigRevision,
			&job.LeaseOwner,
			&leaseUntil,
			&job.Cursor,
			&job.ETag,
		); err != nil {
			return nil, postgresError("scan collection job", err)
		}
		if !leaseUntil.Valid {
			return nil, unavailable("scan collection lease")
		}
		job.LeaseUntil = leaseUntil.Time
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("claim collection jobs", err)
	}
	return jobs, nil
}

func (p *Postgres) ReleaseCollectionJobs(ctx context.Context, jobs []domain.CollectionJob) error {
	return p.ReleaseHealthChecks(ctx, jobs)
}

func (p *Postgres) ScheduleCollections(ctx context.Context, id string, streams []string, nextRun time.Time) error {
	if p == nil || p.pool == nil {
		return unavailable("schedule collections")
	}
	instanceID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	streams, err = normalizeCollectionStreams(streams)
	if err != nil {
		return err
	}
	if len(streams) == 0 {
		return nil
	}
	nextRun = nonZeroTime(nextRun)
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("schedule collections", err)
	}
	defer rollback(tx)
	exists, err := instanceExists(ctx, tx, instanceID)
	if err != nil {
		return err
	}
	if !exists {
		return notFound("schedule collections")
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO collector_states (instance_id, stream, next_run_at)
		SELECT $1, stream, $3
		FROM unnest($2::text[]) AS streams(stream)
		ON CONFLICT (instance_id, stream) DO UPDATE
		SET enabled = true,
			next_run_at = LEAST(collector_states.next_run_at, EXCLUDED.next_run_at)`,
		instanceID,
		streams,
		nextRun,
	); err != nil {
		return postgresError("schedule collections", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit scheduled collections", err)
	}
	return nil
}

func (p *Postgres) CompleteDataCollection(ctx context.Context, completion domain.DataCollectionCompletion) error {
	if p == nil || p.pool == nil {
		return unavailable("complete data collection")
	}
	if completion.Job.Stream != domain.CollectionStreamResources && completion.Job.Stream != domain.CollectionStreamUsage && completion.Job.Stream != domain.CollectionStreamRequests {
		return conflict("complete data collection stream")
	}
	if completion.Requests != nil {
		if err := validateRequestObservations(completion.Requests.Observations); err != nil {
			return err
		}
	}
	instanceID, err := lookupUUID(completion.Job.InstanceID)
	if err != nil {
		return err
	}
	completion.FinishedAt = nonZeroTime(completion.FinishedAt)
	completion.StartedAt = probeTime(completion.StartedAt, completion.FinishedAt)

	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("complete data collection", err)
	}
	defer rollback(tx)

	var currentRevision int64
	var intervalSeconds int
	err = tx.QueryRow(ctx, `
		SELECT config_revision, collection_interval_seconds
		FROM instances
		WHERE id = $1
		FOR UPDATE`, instanceID).Scan(&currentRevision, &intervalSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("complete data collection")
	}
	if err != nil {
		return postgresError("lock collection instance", err)
	}

	var leaseOwner pgtype.Text
	var leaseActive bool
	var failureCount int
	err = tx.QueryRow(ctx, `
		SELECT lease_owner, COALESCE(lease_until > now(), false), failure_count
		FROM collector_states
		WHERE instance_id = $1
		  AND stream = $2
		FOR UPDATE`, instanceID, completion.Job.Stream).Scan(&leaseOwner, &leaseActive, &failureCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return leaseLost("complete data collection")
	}
	if err != nil {
		return postgresError("lock collector state", err)
	}
	if !leaseOwner.Valid || leaseOwner.String != completion.Worker || !leaseActive {
		return leaseLost("complete data collection")
	}

	if completion.Canceled {
		return commitCanceledDataCollection(ctx, tx, instanceID, completion)
	}
	if currentRevision != completion.Job.ExpectedConfigRevision {
		return commitStaleDataCollection(ctx, tx, instanceID, completion)
	}
	if completion.CollectorError != "" {
		return commitFailedDataCollection(ctx, tx, instanceID, completion, failureCount+1)
	}

	status := "succeeded"
	rowsWritten := 0
	etag := ""
	cursor := json.RawMessage(`{}`)
	switch completion.Job.Stream {
	case domain.CollectionStreamResources:
		if completion.Resources == nil {
			return conflict("complete resources collection")
		}
		etag = completion.Resources.ETag
		if completion.Resources.NotModified {
			status = "not_modified"
		} else {
			rowsWritten, err = replaceResourceSnapshot(ctx, tx, instanceID, *completion.Resources)
			if err != nil {
				return err
			}
		}
	case domain.CollectionStreamUsage:
		if completion.Usage == nil {
			return conflict("complete usage collection")
		}
		etag = completion.Usage.ETag
		if completion.Usage.NotModified {
			status = "not_modified"
		} else {
			snapshotPlans, planErr := prepareUsageSnapshotPlans(*completion.Usage)
			if planErr != nil {
				return planErr
			}
			deleted, deleteErr := replaceUsageSnapshots(ctx, tx, instanceID, snapshotPlans)
			if deleteErr != nil {
				return deleteErr
			}
			rowsWritten, err = upsertUsageBuckets(ctx, tx, instanceID, completion.Usage.Buckets)
			if err != nil {
				return err
			}
			rowsWritten += deleted
		}
	case domain.CollectionStreamRequests:
		if completion.Requests == nil {
			return conflict("complete requests collection")
		}
		if len(completion.Requests.Cursor) > 0 {
			if !json.Valid(completion.Requests.Cursor) {
				return conflict("requests collection cursor")
			}
			cursor = completion.Requests.Cursor
		}
		rowsWritten, err = upsertRequestObservations(ctx, tx, instanceID, completion.Requests.Observations)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM request_observations
			WHERE instance_id = $1
			  AND occurred_at < $2`, instanceID, completion.FinishedAt.AddDate(0, 0, -30)); err != nil {
			return postgresError("prune request observations", err)
		}
	}

	if _, err := insertCollectionRun(ctx, tx, collectionRun{
		InstanceID:  instanceID,
		Stream:      completion.Job.Stream,
		Status:      status,
		StartedAt:   completion.StartedAt,
		FinishedAt:  completion.FinishedAt,
		RowsWritten: rowsWritten,
	}); err != nil {
		return err
	}
	nextRun := completion.FinishedAt.Add(collectionDelay(completion.Job.Stream, intervalSeconds))
	tag, err := tx.Exec(ctx, `
		UPDATE collector_states
		SET lease_owner = NULL,
			lease_until = NULL,
			next_run_at = $4,
			etag = NULLIF($5, ''),
			last_success_at = $6,
			failure_count = 0,
			last_error_code = NULL,
			last_error_text = NULL,
			credential_revision = $7
			,cursor = CASE WHEN $2 = 'requests' THEN $8::jsonb ELSE cursor END
		WHERE instance_id = $1
		  AND stream = $2
		  AND lease_owner = $3
		  AND lease_until > now()`,
		instanceID,
		completion.Job.Stream,
		completion.Worker,
		nextRun,
		strings.TrimSpace(etag),
		completion.FinishedAt,
		currentRevision,
		string(cursor),
	)
	if err != nil {
		return postgresError("finish data collection", err)
	}
	if tag.RowsAffected() == 0 {
		return leaseLost("complete data collection")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit data collection", err)
	}
	return nil
}

func (p *Postgres) ListResources(ctx context.Context, filter domain.ResourceFilter) (domain.ResourcePage, error) {
	if p == nil || p.pool == nil {
		return domain.ResourcePage{}, unavailable("list resources")
	}
	var instanceID any
	if strings.TrimSpace(filter.InstanceID) != "" {
		id, err := lookupUUID(filter.InstanceID)
		if err != nil {
			return domain.ResourcePage{}, err
		}
		instanceID = id
	}
	rows, err := p.pool.Query(ctx, `
		SELECT er.id::text, er.instance_id::text, er.kind, er.external_id, er.display_name,
			COALESCE(er.status, ''), er.attributes, er.first_seen_at, er.last_seen_at,
			er.deleted_at, i.name, i.kind, i.enabled, i.collection_interval_seconds,
			cs.stream, COALESCE(cs.enabled, false), cs.last_success_at, cs.next_run_at,
			COALESCE(cs.failure_count, 0), COALESCE(cs.last_error_code, ''),
			COALESCE(cs.lease_until > now(), false)
		FROM external_resources er
		JOIN instances i ON i.id = er.instance_id
		LEFT JOIN collector_states cs
		  ON cs.instance_id = er.instance_id
		 AND cs.stream = 'resources'
		WHERE ($1::uuid IS NULL OR er.instance_id = $1)
		  AND ($2::text = '' OR er.kind = $2)
		  AND ($3::text = '' OR er.status = $3)
		ORDER BY er.id`,
		instanceID,
		strings.TrimSpace(filter.Kind),
		strings.TrimSpace(filter.Status),
	)
	if err != nil {
		return domain.ResourcePage{}, postgresError("list resources", err)
	}
	defer rows.Close()
	records := make([]resourceRecord, 0)
	for rows.Next() {
		var resource domain.ExternalResource
		var instance domain.Instance
		var attributes []byte
		var deletedAt pgtype.Timestamptz
		var streamName pgtype.Text
		var streamEnabled bool
		var lastSuccess pgtype.Timestamptz
		var nextRun pgtype.Timestamptz
		var failureCount int
		var lastErrorCode string
		var leaseActive bool
		if err := rows.Scan(
			&resource.ID,
			&resource.InstanceID,
			&resource.Kind,
			&resource.ExternalID,
			&resource.DisplayName,
			&resource.Status,
			&attributes,
			&resource.FirstSeenAt,
			&resource.LastSeenAt,
			&deletedAt,
			&instance.Name,
			&instance.Kind,
			&instance.Enabled,
			&instance.CollectionIntervalS,
			&streamName,
			&streamEnabled,
			&lastSuccess,
			&nextRun,
			&failureCount,
			&lastErrorCode,
			&leaseActive,
		); err != nil {
			return domain.ResourcePage{}, postgresError("scan resource", err)
		}
		if err := json.Unmarshal(attributes, &resource.Attributes); err != nil {
			return domain.ResourcePage{}, unavailable("decode resource attributes")
		}
		if deletedAt.Valid {
			value := deletedAt.Time
			resource.DeletedAt = &value
		}
		instance.ID = resource.InstanceID
		var stream *domain.CollectionStreamStatus
		if streamName.Valid {
			value := domain.CollectionStreamStatus{
				InstanceID:                instance.ID,
				InstanceName:              instance.Name,
				Kind:                      instance.Kind,
				Stream:                    streamName.String,
				Enabled:                   streamEnabled,
				NextRunAt:                 nextRun.Time,
				FailureCount:              failureCount,
				LastErrorCode:             lastErrorCode,
				InstanceEnabled:           instance.Enabled,
				LeaseActive:               leaseActive,
				CollectionIntervalSeconds: instance.CollectionIntervalS,
			}
			if lastSuccess.Valid {
				seenAt := lastSuccess.Time
				value.LastSuccessAt = &seenAt
			}
			stream = &value
		}
		records = append(records, resourceRecord{resource: resource, instance: instance, stream: stream})
	}
	if err := rows.Err(); err != nil {
		return domain.ResourcePage{}, postgresError("list resources", err)
	}
	return buildResourcePage(records, filter, time.Now().UTC()), nil
}

func (p *Postgres) ListUsageBuckets(ctx context.Context, filter domain.UsageFilter) ([]domain.UsageBucket, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list usage buckets")
	}
	var instanceID any
	if strings.TrimSpace(filter.InstanceID) != "" {
		id, err := lookupUUID(filter.InstanceID)
		if err != nil {
			return nil, err
		}
		instanceID = id
	}
	layer := strings.TrimSpace(string(filter.Layer))
	if layer != "" && filter.Layer != domain.MeasurementEdge && filter.Layer != domain.MeasurementUpstream {
		return nil, conflict("usage layer")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, instance_id::text, measurement_layer, source_stream, source_key,
			bucket_start, bucket_end, COALESCE(model, ''), COALESCE(resource_id::text, ''),
			COALESCE(requests, 0), COALESCE(attempts, 0), COALESCE(successes, 0),
			COALESCE(errors, 0), COALESCE(input_tokens, 0), COALESCE(output_tokens, 0),
			COALESCE(cached_tokens, 0),
			COALESCE(total_tokens, COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cached_tokens, 0)),
			COALESCE(cost_microunits, 0)::bigint,
			COALESCE(currency, ''), source_native_units, available_metrics,
			quality_flags, dimensions
		FROM usage_buckets
		WHERE ($1::uuid IS NULL OR instance_id = $1)
		  AND tenant_key IS NULL
		  AND ($2::text = '' OR measurement_layer = $2)
		  AND bucket_end > $3
		  AND bucket_start < $4
		ORDER BY bucket_start, instance_id, source_stream, source_key`,
		instanceID,
		layer,
		filter.From,
		filter.To,
	)
	if err != nil {
		return nil, postgresError("list usage buckets", err)
	}
	defer rows.Close()
	buckets := make([]domain.UsageBucket, 0)
	for rows.Next() {
		var bucket domain.UsageBucket
		var layerValue string
		var nativeUnits []byte
		var qualityFlags []byte
		var dimensions []byte
		if err := rows.Scan(
			&bucket.ID,
			&bucket.InstanceID,
			&layerValue,
			&bucket.SourceStream,
			&bucket.SourceKey,
			&bucket.BucketStart,
			&bucket.BucketEnd,
			&bucket.Model,
			&bucket.ResourceID,
			&bucket.Requests,
			&bucket.Attempts,
			&bucket.Successes,
			&bucket.Errors,
			&bucket.InputTokens,
			&bucket.OutputTokens,
			&bucket.CachedTokens,
			&bucket.TotalTokens,
			&bucket.CostMicrounits,
			&bucket.Currency,
			&nativeUnits,
			&bucket.AvailableMetrics,
			&qualityFlags,
			&dimensions,
		); err != nil {
			return nil, postgresError("scan usage bucket", err)
		}
		bucket.MeasurementLayer = domain.MeasurementLayer(layerValue)
		if err := json.Unmarshal(nativeUnits, &bucket.SourceNativeUnits); err != nil {
			return nil, unavailable("decode usage native units")
		}
		if err := json.Unmarshal(qualityFlags, &bucket.QualityFlags); err != nil {
			return nil, unavailable("decode usage quality flags")
		}
		if err := json.Unmarshal(dimensions, &bucket.Dimensions); err != nil {
			return nil, unavailable("decode usage dimensions")
		}
		buckets = append(buckets, bucket)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list usage buckets", err)
	}
	return buckets, nil
}

func commitCanceledDataCollection(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, completion domain.DataCollectionCompletion) error {
	tag, err := tx.Exec(ctx, `
		UPDATE collector_states
		SET lease_owner = NULL,
			lease_until = NULL,
			next_run_at = now()
		WHERE instance_id = $1
		  AND stream = $2
		  AND lease_owner = $3
		  AND lease_until > now()`, instanceID, completion.Job.Stream, completion.Worker)
	if err != nil {
		return postgresError("cancel data collection", err)
	}
	if tag.RowsAffected() == 0 {
		return leaseLost("complete data collection")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit canceled data collection", err)
	}
	return nil
}

func commitStaleDataCollection(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, completion domain.DataCollectionCompletion) error {
	if _, err := insertCollectionRun(ctx, tx, collectionRun{
		InstanceID: instanceID,
		Stream:     completion.Job.Stream,
		Status:     "not_modified",
		StartedAt:  completion.StartedAt,
		FinishedAt: completion.FinishedAt,
		ErrorCode:  "stale_configuration",
		ErrorText:  "instance configuration changed during collection",
	}); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE collector_states
		SET lease_owner = NULL,
			lease_until = NULL,
			next_run_at = now(),
			failure_count = 0,
			last_error_code = NULL,
			last_error_text = NULL
		WHERE instance_id = $1
		  AND stream = $2
		  AND lease_owner = $3
		  AND lease_until > now()`, instanceID, completion.Job.Stream, completion.Worker)
	if err != nil {
		return postgresError("release stale data collection", err)
	}
	if tag.RowsAffected() == 0 {
		return leaseLost("complete data collection")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit stale data collection", err)
	}
	return nil
}

func commitFailedDataCollection(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, completion domain.DataCollectionCompletion, failureCount int) error {
	if _, err := insertCollectionRun(ctx, tx, collectionRun{
		InstanceID: instanceID,
		Stream:     completion.Job.Stream,
		Status:     "failed",
		StartedAt:  completion.StartedAt,
		FinishedAt: completion.FinishedAt,
		ErrorCode:  "collector_error",
		ErrorText:  completion.CollectorError,
	}); err != nil {
		return err
	}
	nextRun := completion.FinishedAt.Add(collectorBackoff(failureCount))
	tag, err := tx.Exec(ctx, `
		UPDATE collector_states
		SET lease_owner = NULL,
			lease_until = NULL,
			next_run_at = $4,
			failure_count = $5,
			last_error_code = 'collector_error',
			last_error_text = $6
		WHERE instance_id = $1
		  AND stream = $2
		  AND lease_owner = $3
		  AND lease_until > now()`,
		instanceID,
		completion.Job.Stream,
		completion.Worker,
		nextRun,
		failureCount,
		completion.CollectorError,
	)
	if err != nil {
		return postgresError("fail data collection", err)
	}
	if tag.RowsAffected() == 0 {
		return leaseLost("complete data collection")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit failed data collection", err)
	}
	return nil
}

func replaceResourceSnapshot(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, collection domain.ResourceCollection) (int, error) {
	kinds := collection.ResourceKinds()
	if len(kinds) == 0 {
		return 0, conflict("resource kind")
	}
	allowedKinds := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		allowedKinds[kind] = struct{}{}
	}
	collectedAt := probeTime(collection.CollectedAt, time.Now().UTC())
	type resourceInput struct {
		Kind        string         `json:"kind"`
		ExternalID  string         `json:"external_id"`
		DisplayName string         `json:"display_name"`
		Status      string         `json:"status"`
		Attributes  map[string]any `json:"attributes"`
	}
	inputs := make([]resourceInput, 0, len(collection.Resources))
	for _, resource := range collection.Resources {
		kind := strings.TrimSpace(resource.Kind)
		if _, allowed := allowedKinds[kind]; !allowed || strings.TrimSpace(resource.ExternalID) == "" {
			return 0, conflict("resource snapshot")
		}
		displayName := strings.TrimSpace(resource.DisplayName)
		if displayName == "" {
			displayName = resource.ExternalID
		}
		attributes := resource.Attributes
		if attributes == nil {
			attributes = map[string]any{}
		}
		inputs = append(inputs, resourceInput{
			Kind:        kind,
			ExternalID:  resource.ExternalID,
			DisplayName: displayName,
			Status:      strings.TrimSpace(resource.Status),
			Attributes:  attributes,
		})
	}
	payload, err := json.Marshal(inputs)
	if err != nil {
		return 0, conflict("encode resource snapshot")
	}
	if len(inputs) > 0 {
		if _, err := tx.Exec(ctx, `
			WITH incoming AS (
				SELECT *
				FROM jsonb_to_recordset($2::jsonb) AS values_to_upsert(
					kind text,
					external_id text,
					display_name text,
					status text,
					attributes jsonb
				)
			)
			INSERT INTO external_resources (
				instance_id, kind, external_id, display_name, status,
				attributes, first_seen_at, last_seen_at, deleted_at
			)
			SELECT $1, kind, external_id, display_name, NULLIF(status, ''),
				COALESCE(attributes, '{}'::jsonb), $3, $3, NULL
			FROM incoming
			ON CONFLICT (instance_id, kind, external_id) DO UPDATE
			SET display_name = EXCLUDED.display_name,
				status = EXCLUDED.status,
				attributes = EXCLUDED.attributes,
				last_seen_at = EXCLUDED.last_seen_at,
				deleted_at = NULL`, instanceID, string(payload), collectedAt); err != nil {
			return 0, postgresError("upsert resource snapshot", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		WITH incoming AS (
			SELECT kind, external_id
			FROM jsonb_to_recordset($3::jsonb) AS values_seen(kind text, external_id text)
		)
		UPDATE external_resources resource
		SET deleted_at = $4
		WHERE resource.instance_id = $1
		  AND resource.kind = ANY($2::text[])
		  AND deleted_at IS NULL
		  AND NOT EXISTS (
			SELECT 1 FROM incoming
			WHERE incoming.kind = resource.kind
			  AND incoming.external_id = resource.external_id
		  )`, instanceID, kinds, string(payload), collectedAt); err != nil {
		return 0, postgresError("retire missing resources", err)
	}
	return len(inputs), nil
}

func upsertUsageBuckets(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, buckets []domain.UsageBucket) (int, error) {
	if len(buckets) == 0 {
		return 0, nil
	}
	batch := &pgx.Batch{}
	for _, bucket := range buckets {
		if bucket.MeasurementLayer != domain.MeasurementEdge && bucket.MeasurementLayer != domain.MeasurementUpstream {
			return 0, conflict("usage measurement layer")
		}
		if strings.TrimSpace(bucket.SourceStream) == "" || strings.TrimSpace(bucket.SourceKey) == "" || !bucket.BucketStart.Before(bucket.BucketEnd) {
			return 0, conflict("usage bucket")
		}
		if !validTenantKey(bucket.TenantKey) || !validTenantKey(bucket.CredentialKey) ||
			bucket.ChargeMicrounits < 0 || bucket.CostMicrounits < 0 ||
			!validCurrencyCode(bucket.Currency, 16) {
			return 0, conflict("usage tenant metrics")
		}
		nativeUnits, err := json.Marshal(nonNilMap(bucket.SourceNativeUnits))
		if err != nil {
			return 0, conflict("encode usage native units")
		}
		qualityFlags, err := json.Marshal(nonNilMap(bucket.QualityFlags))
		if err != nil {
			return 0, conflict("encode usage quality flags")
		}
		dimensions, err := json.Marshal(nonNilMap(bucket.Dimensions))
		if err != nil {
			return 0, conflict("encode usage dimensions")
		}
		var resourceID any
		if strings.TrimSpace(bucket.ResourceID) != "" {
			value, err := lookupUUID(bucket.ResourceID)
			if err != nil {
				return 0, conflict("usage resource")
			}
			resourceID = value
		}
		batch.Queue(`
			INSERT INTO usage_buckets (
				instance_id, measurement_layer, source_stream, source_key,
				bucket_start, bucket_end, model, resource_id,
				requests, attempts, successes, errors,
				input_tokens, output_tokens, cached_tokens, total_tokens,
				tenant_key, credential_key, charge_microunits,
				cost_microunits, currency, source_native_units,
				available_metrics, quality_flags, dimensions
			)
			VALUES (
				$1, $2, $3, $4,
				$5, $6, NULLIF($7, ''), $8,
				$9, $10, $11, $12,
				$13, $14, $15, $16,
				NULLIF($17, ''), NULLIF($18, ''), $19,
				$20, NULLIF($21, ''), $22::jsonb,
				$23, $24::jsonb, $25::jsonb
			)
			ON CONFLICT (instance_id, source_stream, source_key) DO UPDATE
			SET measurement_layer = EXCLUDED.measurement_layer,
				bucket_start = EXCLUDED.bucket_start,
				bucket_end = EXCLUDED.bucket_end,
				model = EXCLUDED.model,
				resource_id = EXCLUDED.resource_id,
				requests = CASE WHEN $26 THEN GREATEST(usage_buckets.requests, EXCLUDED.requests) ELSE EXCLUDED.requests END,
				attempts = CASE WHEN $26 THEN GREATEST(usage_buckets.attempts, EXCLUDED.attempts) ELSE EXCLUDED.attempts END,
				successes = CASE WHEN $26 THEN GREATEST(usage_buckets.successes, EXCLUDED.successes) ELSE EXCLUDED.successes END,
				errors = CASE WHEN $26 THEN GREATEST(usage_buckets.errors, EXCLUDED.errors) ELSE EXCLUDED.errors END,
				input_tokens = CASE WHEN $26 THEN GREATEST(usage_buckets.input_tokens, EXCLUDED.input_tokens) ELSE EXCLUDED.input_tokens END,
				output_tokens = CASE WHEN $26 THEN GREATEST(usage_buckets.output_tokens, EXCLUDED.output_tokens) ELSE EXCLUDED.output_tokens END,
				cached_tokens = CASE WHEN $26 THEN GREATEST(usage_buckets.cached_tokens, EXCLUDED.cached_tokens) ELSE EXCLUDED.cached_tokens END,
				total_tokens = CASE WHEN $26 THEN GREATEST(usage_buckets.total_tokens, EXCLUDED.total_tokens) ELSE EXCLUDED.total_tokens END,
				tenant_key = EXCLUDED.tenant_key,
				credential_key = EXCLUDED.credential_key,
				charge_microunits = CASE WHEN $26 THEN GREATEST(usage_buckets.charge_microunits, EXCLUDED.charge_microunits) ELSE EXCLUDED.charge_microunits END,
				cost_microunits = CASE WHEN $26 THEN GREATEST(usage_buckets.cost_microunits, EXCLUDED.cost_microunits) ELSE EXCLUDED.cost_microunits END,
				currency = EXCLUDED.currency,
				source_native_units = EXCLUDED.source_native_units,
				available_metrics = EXCLUDED.available_metrics,
				quality_flags = EXCLUDED.quality_flags,
				dimensions = EXCLUDED.dimensions`,
			instanceID,
			bucket.MeasurementLayer,
			bucket.SourceStream,
			bucket.SourceKey,
			bucket.BucketStart,
			bucket.BucketEnd,
			bucket.Model,
			resourceID,
			bucket.Requests,
			bucket.Attempts,
			bucket.Successes,
			bucket.Errors,
			bucket.InputTokens,
			bucket.OutputTokens,
			bucket.CachedTokens,
			bucket.TotalTokens,
			bucket.TenantKey,
			bucket.CredentialKey,
			bucket.ChargeMicrounits,
			bucket.CostMicrounits,
			bucket.Currency,
			string(nativeUnits),
			nonNilStrings(bucket.AvailableMetrics),
			string(qualityFlags),
			string(dimensions),
			bucket.MergeMaxCounters,
		)
	}
	results := tx.SendBatch(ctx, batch)
	for range buckets {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return 0, postgresError("upsert usage buckets", err)
		}
	}
	if err := results.Close(); err != nil {
		return 0, postgresError("upsert usage buckets", err)
	}
	return len(buckets), nil
}

func replaceUsageSnapshots(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, plans []usageSnapshotPlan) (int, error) {
	deleted := 0
	for _, plan := range plans {
		tag, err := tx.Exec(ctx, `
			DELETE FROM usage_buckets
			WHERE instance_id = $1
			  AND source_stream = $2
			  AND bucket_start >= $3
			  AND bucket_start < $4
			  AND NOT (source_key = ANY($5::text[]))`,
			instanceID,
			plan.sourceStream,
			plan.from,
			plan.to,
			plan.sourceKeys,
		)
		if err != nil {
			return 0, postgresError("replace usage snapshot", err)
		}
		deleted += int(tag.RowsAffected())
	}
	return deleted, nil
}

func normalizeCollectionStreams(streams []string) ([]string, error) {
	seen := make(map[string]struct{}, len(streams))
	result := make([]string, 0, len(streams))
	for _, stream := range streams {
		stream = strings.TrimSpace(stream)
		switch stream {
		case domain.CollectionStreamHealth, domain.CollectionStreamResources, domain.CollectionStreamUsage, domain.CollectionStreamRequests:
		default:
			return nil, fmt.Errorf("%w: unsupported collection stream", ErrConflict)
		}
		if _, exists := seen[stream]; exists {
			continue
		}
		seen[stream] = struct{}{}
		result = append(result, stream)
	}
	return result, nil
}

func collectionDelay(stream string, intervalSeconds int) time.Duration {
	delay := time.Duration(intervalSeconds) * time.Second
	if delay <= 0 {
		delay = time.Minute
	}
	switch stream {
	case domain.CollectionStreamResources:
		if delay < 5*time.Minute {
			return 5 * time.Minute
		}
	case domain.CollectionStreamUsage:
		if delay < time.Minute {
			return time.Minute
		}
	case domain.CollectionStreamRequests:
		if delay < time.Minute {
			return time.Minute
		}
	}
	return delay
}

func nonNilMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return value
}

func nonNilStrings(value []string) []string {
	if value == nil {
		return []string{}
	}
	return value
}
