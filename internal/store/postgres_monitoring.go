package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (p *Postgres) GetResourceDetail(ctx context.Context, id string) (domain.ResourceDetail, error) {
	if p == nil || p.pool == nil {
		return domain.ResourceDetail{}, unavailable("get resource detail")
	}
	resourceID, err := lookupUUID(id)
	if err != nil {
		return domain.ResourceDetail{}, err
	}
	var resource domain.ExternalResource
	var attributes []byte
	var deletedAt pgtype.Timestamptz
	err = p.pool.QueryRow(ctx, `
		SELECT id::text, instance_id::text, kind, external_id, display_name,
			COALESCE(status, ''), attributes, first_seen_at, last_seen_at, deleted_at
		FROM external_resources
		WHERE id = $1`, resourceID).Scan(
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
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ResourceDetail{}, notFound("get resource detail")
	}
	if err != nil {
		return domain.ResourceDetail{}, postgresError("get resource detail", err)
	}
	if err := json.Unmarshal(attributes, &resource.Attributes); err != nil {
		return domain.ResourceDetail{}, unavailable("decode resource attributes")
	}
	if deletedAt.Valid {
		value := deletedAt.Time
		resource.DeletedAt = &value
	}
	instance, err := p.GetInstance(ctx, resource.InstanceID)
	if err != nil {
		return domain.ResourceDetail{}, err
	}
	streams, err := p.ListCollectionStreams(ctx, domain.CollectionStreamFilter{InstanceID: instance.ID, Stream: domain.CollectionStreamResources})
	if err != nil {
		return domain.ResourceDetail{}, err
	}
	var stream *domain.CollectionStreamStatus
	if len(streams) > 0 {
		value := streams[0]
		stream = &value
	}
	resource.Assessment = assessResource(resource, stream, time.Now().UTC())
	return domain.ResourceDetail{
		Resource:         resource,
		Instance:         instance,
		CollectionStream: stream,
		Actions:          []domain.ResourceAction{},
		Operations:       []domain.ManagementOperation{},
	}, nil
}

func (p *Postgres) ListCollectionStreams(ctx context.Context, filter domain.CollectionStreamFilter) ([]domain.CollectionStreamStatus, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list collection streams")
	}
	var instanceID any
	if strings.TrimSpace(filter.InstanceID) != "" {
		value, err := lookupUUID(filter.InstanceID)
		if err != nil {
			return nil, err
		}
		instanceID = value
	}
	rows, err := p.pool.Query(ctx, `
		SELECT cs.instance_id::text, i.name, i.kind, cs.stream, cs.enabled,
			cs.last_success_at, cs.next_run_at, cs.failure_count,
			COALESCE(cs.last_error_code, ''), i.enabled,
			COALESCE(cs.lease_until > now(), false), i.collection_interval_seconds,
			latest.status, latest.started_at, latest.finished_at,
			COALESCE(latest.rows_written, 0), COALESCE(latest.error_code, '')
		FROM collector_states cs
		JOIN instances i ON i.id = cs.instance_id
		LEFT JOIN LATERAL (
			SELECT status, started_at, finished_at, rows_written, error_code
			FROM collection_runs cr
			WHERE cr.instance_id = cs.instance_id
			  AND cr.stream = cs.stream
			ORDER BY cr.started_at DESC
			LIMIT 1
		) latest ON true
		WHERE ($1::uuid IS NULL OR cs.instance_id = $1)
		  AND ($2::text = '' OR cs.stream = $2)
		ORDER BY i.name, cs.stream`, instanceID, strings.TrimSpace(filter.Stream))
	if err != nil {
		return nil, postgresError("list collection streams", err)
	}
	defer rows.Close()
	now := time.Now().UTC()
	result := make([]domain.CollectionStreamStatus, 0)
	for rows.Next() {
		var status domain.CollectionStreamStatus
		var kind string
		var lastSuccess pgtype.Timestamptz
		var latestStatus pgtype.Text
		var latestStarted pgtype.Timestamptz
		var latestFinished pgtype.Timestamptz
		var rowsWritten int
		var latestErrorCode string
		if err := rows.Scan(
			&status.InstanceID,
			&status.InstanceName,
			&kind,
			&status.Stream,
			&status.Enabled,
			&lastSuccess,
			&status.NextRunAt,
			&status.FailureCount,
			&status.LastErrorCode,
			&status.InstanceEnabled,
			&status.LeaseActive,
			&status.CollectionIntervalSeconds,
			&latestStatus,
			&latestStarted,
			&latestFinished,
			&rowsWritten,
			&latestErrorCode,
		); err != nil {
			return nil, postgresError("scan collection stream", err)
		}
		status.Kind = domain.PlatformKind(kind)
		if lastSuccess.Valid {
			value := lastSuccess.Time
			status.LastSuccessAt = &value
		}
		if latestStatus.Valid && latestStarted.Valid {
			run := &domain.CollectionRunSummary{
				Status:      latestStatus.String,
				StartedAt:   latestStarted.Time,
				RowsWritten: rowsWritten,
				ErrorCode:   latestErrorCode,
			}
			if latestFinished.Valid {
				value := latestFinished.Time
				run.FinishedAt = &value
				run.DurationMS = value.Sub(run.StartedAt).Milliseconds()
			}
			status.LatestRun = run
		}
		deriveCollectionStreamState(&status, now)
		result = append(result, status)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list collection streams", err)
	}
	return result, nil
}

func (p *Postgres) AggregateUsage(ctx context.Context, filter domain.UsageFilter) (domain.UsageReport, error) {
	if p == nil || p.pool == nil {
		return domain.UsageReport{}, unavailable("aggregate usage")
	}
	instanceID, layer, err := usageQuerySelectors(filter)
	if err != nil {
		return domain.UsageReport{}, err
	}
	current, err := p.aggregateUsageLayers(ctx, instanceID, layer, filter.From, filter.To)
	if err != nil {
		return domain.UsageReport{}, err
	}
	previous, err := p.aggregateUsageLayers(ctx, instanceID, layer, filter.PreviousFrom, filter.PreviousTo)
	if err != nil {
		return domain.UsageReport{}, err
	}
	points, err := p.aggregateUsagePoints(ctx, instanceID, layer, filter.From, filter.To)
	if err != nil {
		return domain.UsageReport{}, err
	}
	sources, err := p.aggregateUsageSources(ctx, instanceID, layer, filter)
	if err != nil {
		return domain.UsageReport{}, err
	}
	return domain.UsageReport{
		From:              filter.From,
		To:                filter.To,
		PreviousFrom:      filter.PreviousFrom,
		PreviousTo:        filter.PreviousTo,
		Summaries:         current,
		PreviousSummaries: previous,
		Points:            points,
		Sources:           sources,
		MetricCoverage:    []domain.UsageMetricCoverage{},
	}, nil
}

func usageQuerySelectors(filter domain.UsageFilter) (any, string, error) {
	var instanceID any
	if strings.TrimSpace(filter.InstanceID) != "" {
		value, err := lookupUUID(filter.InstanceID)
		if err != nil {
			return nil, "", err
		}
		instanceID = value
	}
	layer := strings.TrimSpace(string(filter.Layer))
	if layer != "" && filter.Layer != domain.MeasurementEdge && filter.Layer != domain.MeasurementUpstream {
		return nil, "", conflict("usage layer")
	}
	return instanceID, layer, nil
}

func emptyUsageLayerSummaries() map[domain.MeasurementLayer]*domain.UsageLayerSummary {
	return map[domain.MeasurementLayer]*domain.UsageLayerSummary{
		domain.MeasurementEdge:     {Layer: domain.MeasurementEdge, Currency: "USD"},
		domain.MeasurementUpstream: {Layer: domain.MeasurementUpstream, Currency: "USD"},
	}
}

func (p *Postgres) aggregateUsageLayers(ctx context.Context, instanceID any, layer string, from, to time.Time) ([]domain.UsageLayerSummary, error) {
	values := emptyUsageLayerSummaries()
	rows, err := p.pool.Query(ctx, `
		SELECT measurement_layer,
			COALESCE(sum(requests), 0)::bigint,
			COALESCE(sum(attempts), 0)::bigint,
			COALESCE(sum(successes), 0)::bigint,
			COALESCE(sum(errors), 0)::bigint,
			COALESCE(sum(input_tokens), 0)::bigint,
			COALESCE(sum(output_tokens), 0)::bigint,
			COALESCE(sum(cached_tokens), 0)::bigint,
			COALESCE(sum(COALESCE(total_tokens, COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cached_tokens, 0))), 0)::bigint,
			COALESCE(sum(cost_microunits), 0)::bigint,
			COALESCE(max(NULLIF(currency, '')), 'USD')
		FROM usage_buckets u
		WHERE ($1::uuid IS NULL OR instance_id = $1)
		  AND u.tenant_key IS NULL
		  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
			SELECT 1
			FROM instance_relationships usage_authority
			WHERE usage_authority.relationship = 'manages'
			  AND usage_authority.enabled
			  AND usage_authority.target_instance_id = u.instance_id
		  ))
		  AND ($2::text = '' OR measurement_layer = $2)
		  AND bucket_end > $3
		  AND bucket_start < $4
		  AND source_stream <> 'usage_dimensions'
		  AND model IS NULL
		  AND resource_id IS NULL
		GROUP BY measurement_layer`, instanceID, layer, from, to)
	if err != nil {
		return nil, postgresError("aggregate usage layers", err)
	}
	defer rows.Close()
	for rows.Next() {
		var layerValue string
		var summary domain.UsageLayerSummary
		if err := rows.Scan(
			&layerValue,
			&summary.Requests,
			&summary.Attempts,
			&summary.Successes,
			&summary.Errors,
			&summary.InputTokens,
			&summary.OutputTokens,
			&summary.CachedTokens,
			&summary.TotalTokens,
			&summary.CostMicrounits,
			&summary.Currency,
		); err != nil {
			return nil, postgresError("scan usage layer aggregate", err)
		}
		summary.Layer = domain.MeasurementLayer(layerValue)
		values[summary.Layer] = &summary
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("aggregate usage layers", err)
	}
	return []domain.UsageLayerSummary{*values[domain.MeasurementEdge], *values[domain.MeasurementUpstream]}, nil
}

func (p *Postgres) aggregateUsagePoints(ctx context.Context, instanceID any, layer string, from, to time.Time) ([]domain.UsagePoint, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT date_trunc('day', bucket_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC',
			COALESCE(sum(requests) FILTER (WHERE measurement_layer = 'edge'), 0)::bigint,
			COALESCE(sum(attempts) FILTER (WHERE measurement_layer = 'upstream'), 0)::bigint,
			COALESCE(sum(errors), 0)::bigint,
			COALESCE(sum(input_tokens), 0)::bigint,
			COALESCE(sum(output_tokens), 0)::bigint,
			COALESCE(sum(cached_tokens), 0)::bigint,
			COALESCE(sum(COALESCE(total_tokens, COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cached_tokens, 0))), 0)::bigint,
			COALESCE(sum(cost_microunits), 0)::bigint
		FROM usage_buckets u
		WHERE ($1::uuid IS NULL OR instance_id = $1)
		  AND u.tenant_key IS NULL
		  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
			SELECT 1
			FROM instance_relationships usage_authority
			WHERE usage_authority.relationship = 'manages'
			  AND usage_authority.enabled
			  AND usage_authority.target_instance_id = u.instance_id
		  ))
		  AND ($2::text = '' OR measurement_layer = $2)
		  AND bucket_end > $3
		  AND bucket_start < $4
		  AND source_stream <> 'usage_dimensions'
		  AND model IS NULL
		  AND resource_id IS NULL
		GROUP BY 1
		ORDER BY 1`, instanceID, layer, from, to)
	if err != nil {
		return nil, postgresError("aggregate usage points", err)
	}
	defer rows.Close()
	points := make([]domain.UsagePoint, 0)
	for rows.Next() {
		var point domain.UsagePoint
		if err := rows.Scan(
			&point.Timestamp,
			&point.EdgeRequests,
			&point.UpstreamAttempts,
			&point.Errors,
			&point.InputTokens,
			&point.OutputTokens,
			&point.CachedTokens,
			&point.TotalTokens,
			&point.CostMicrounits,
		); err != nil {
			return nil, postgresError("scan usage point aggregate", err)
		}
		points = append(points, point)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("aggregate usage points", err)
	}
	return points, nil
}

func (p *Postgres) aggregateUsageSources(ctx context.Context, instanceID any, layer string, filter domain.UsageFilter) ([]domain.UsageSourceSummary, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT i.id::text, i.name, i.kind, i.measurement_layer,
			cs.last_success_at, cs.failure_count,
			count(u.id) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4),
			count(u.id) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6),
			COALESCE(sum(u.requests) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.attempts) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.successes) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.errors) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.input_tokens) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.output_tokens) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.cached_tokens) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(COALESCE(u.total_tokens, COALESCE(u.input_tokens, 0) + COALESCE(u.output_tokens, 0) + COALESCE(u.cached_tokens, 0))) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.cost_microunits) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint,
			COALESCE(sum(u.requests) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.attempts) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.successes) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.errors) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.input_tokens) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.output_tokens) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.cached_tokens) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(COALESCE(u.total_tokens, COALESCE(u.input_tokens, 0) + COALESCE(u.output_tokens, 0) + COALESCE(u.cached_tokens, 0))) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			COALESCE(sum(u.cost_microunits) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint,
			max(u.bucket_end)
		FROM instances i
		JOIN collector_states cs
		  ON cs.instance_id = i.id
		 AND cs.stream = 'usage'
		LEFT JOIN usage_buckets u
		  ON u.instance_id = i.id
		 AND u.tenant_key IS NULL
		 AND u.bucket_end > $5
		 AND u.bucket_start < $4
		 AND u.source_stream <> 'usage_dimensions'
		 AND u.model IS NULL
		 AND u.resource_id IS NULL
		WHERE ($1::uuid IS NULL OR i.id = $1)
		  AND ($2::text = '' OR i.measurement_layer = $2)
		  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
			SELECT 1
			FROM instance_relationships usage_authority
			WHERE usage_authority.relationship = 'manages'
			  AND usage_authority.enabled
			  AND usage_authority.target_instance_id = i.id
		  ))
		GROUP BY i.id, i.name, i.kind, i.measurement_layer, cs.last_success_at, cs.failure_count
		ORDER BY i.name`,
		instanceID,
		layer,
		filter.From,
		filter.To,
		filter.PreviousFrom,
		filter.PreviousTo,
	)
	if err != nil {
		return nil, postgresError("aggregate usage sources", err)
	}
	sources := make([]domain.UsageSourceSummary, 0)
	for rows.Next() {
		var source domain.UsageSourceSummary
		var kind string
		var layerValue string
		var lastSuccess pgtype.Timestamptz
		var lastBucket pgtype.Timestamptz
		if err := rows.Scan(
			&source.InstanceID,
			&source.InstanceName,
			&kind,
			&layerValue,
			&lastSuccess,
			&source.FailureCount,
			&source.CurrentBuckets,
			&source.PreviousBuckets,
			&source.Current.Requests,
			&source.Current.Attempts,
			&source.Current.Successes,
			&source.Current.Errors,
			&source.Current.InputTokens,
			&source.Current.OutputTokens,
			&source.Current.CachedTokens,
			&source.Current.TotalTokens,
			&source.Current.CostMicrounits,
			&source.Previous.Requests,
			&source.Previous.Attempts,
			&source.Previous.Successes,
			&source.Previous.Errors,
			&source.Previous.InputTokens,
			&source.Previous.OutputTokens,
			&source.Previous.CachedTokens,
			&source.Previous.TotalTokens,
			&source.Previous.CostMicrounits,
			&lastBucket,
		); err != nil {
			rows.Close()
			return nil, postgresError("scan usage source aggregate", err)
		}
		source.Kind = domain.PlatformKind(kind)
		source.Layer = domain.MeasurementLayer(layerValue)
		source.AvailableMetrics = []string{}
		source.QualityFlags = map[string]any{}
		source.MetricBuckets = map[string]int{}
		if lastSuccess.Valid {
			value := lastSuccess.Time
			source.LastSuccessAt = &value
		}
		if lastBucket.Valid {
			value := lastBucket.Time
			source.LastBucketAt = &value
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, postgresError("aggregate usage sources", err)
	}
	rows.Close()

	byID := make(map[string]*domain.UsageSourceSummary, len(sources))
	for index := range sources {
		byID[sources[index].InstanceID] = &sources[index]
	}
	if err := p.loadUsageSourceMetrics(ctx, instanceID, layer, filter.From, filter.To, byID); err != nil {
		return nil, err
	}
	if err := p.loadUsageSourceQualityFlags(ctx, instanceID, layer, filter.From, filter.To, byID); err != nil {
		return nil, err
	}
	for index := range sources {
		sources[index].AvailableMetrics = uniqueSortedStrings(sources[index].AvailableMetrics)
	}
	sortUsageSources(sources)
	return sources, nil
}

func (p *Postgres) loadUsageSourceMetrics(
	ctx context.Context,
	instanceID any,
	layer string,
	from time.Time,
	to time.Time,
	byID map[string]*domain.UsageSourceSummary,
) error {
	rows, err := p.pool.Query(ctx, `
		SELECT u.instance_id::text, metric, count(*)
		FROM usage_buckets u
		CROSS JOIN LATERAL unnest(u.available_metrics) AS metrics(metric)
		WHERE ($1::uuid IS NULL OR u.instance_id = $1)
		  AND u.tenant_key IS NULL
		  AND ($2::text = '' OR u.measurement_layer = $2)
		  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
			SELECT 1
			FROM instance_relationships usage_authority
			WHERE usage_authority.relationship = 'manages'
			  AND usage_authority.enabled
			  AND usage_authority.target_instance_id = u.instance_id
		  ))
		  AND u.bucket_end > $3
		  AND u.bucket_start < $4
		  AND u.source_stream <> 'usage_dimensions'
		  AND u.model IS NULL
		  AND u.resource_id IS NULL
		GROUP BY u.instance_id, metric`, instanceID, layer, from, to)
	if err != nil {
		return postgresError("load usage source metrics", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var metric string
		var count int
		if err := rows.Scan(&id, &metric, &count); err != nil {
			return postgresError("scan usage source metric", err)
		}
		if source := byID[id]; source != nil {
			source.AvailableMetrics = append(source.AvailableMetrics, metric)
			source.MetricBuckets[metric] = count
		}
	}
	if err := rows.Err(); err != nil {
		return postgresError("load usage source metrics", err)
	}
	return nil
}

func (p *Postgres) loadUsageSourceQualityFlags(
	ctx context.Context,
	instanceID any,
	layer string,
	from time.Time,
	to time.Time,
	byID map[string]*domain.UsageSourceSummary,
) error {
	rows, err := p.pool.Query(ctx, `
		SELECT DISTINCT ON (u.instance_id) u.instance_id::text, u.quality_flags
		FROM usage_buckets u
		WHERE ($1::uuid IS NULL OR u.instance_id = $1)
		  AND u.tenant_key IS NULL
		  AND ($2::text = '' OR u.measurement_layer = $2)
		  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
			SELECT 1
			FROM instance_relationships usage_authority
			WHERE usage_authority.relationship = 'manages'
			  AND usage_authority.enabled
			  AND usage_authority.target_instance_id = u.instance_id
		  ))
		  AND u.bucket_end > $3
		  AND u.bucket_start < $4
		  AND u.source_stream <> 'usage_dimensions'
		  AND u.model IS NULL
		  AND u.resource_id IS NULL
		ORDER BY u.instance_id, u.bucket_end DESC, u.id DESC`, instanceID, layer, from, to)
	if err != nil {
		return postgresError("load usage source quality flags", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var encoded []byte
		if err := rows.Scan(&id, &encoded); err != nil {
			return postgresError("scan usage source quality flags", err)
		}
		source := byID[id]
		if source == nil {
			continue
		}
		if err := json.Unmarshal(encoded, &source.QualityFlags); err != nil {
			return unavailable("decode usage source quality flags")
		}
	}
	if err := rows.Err(); err != nil {
		return postgresError("load usage source quality flags", err)
	}
	return nil
}

func sortUsageSources(values []domain.UsageSourceSummary) {
	sort.Slice(values, func(i, j int) bool {
		if values[i].InstanceName == values[j].InstanceName {
			return values[i].InstanceID < values[j].InstanceID
		}
		return values[i].InstanceName < values[j].InstanceName
	})
}

func (p *Postgres) AggregateUsageBreakdown(ctx context.Context, filter domain.UsageBreakdownFilter) (domain.UsageBreakdownReport, error) {
	if p == nil || p.pool == nil {
		return domain.UsageBreakdownReport{}, unavailable("aggregate usage breakdown")
	}
	var instanceID any
	if strings.TrimSpace(filter.InstanceID) != "" {
		value, err := lookupUUID(filter.InstanceID)
		if err != nil {
			return domain.UsageBreakdownReport{}, err
		}
		instanceID = value
	}
	layer := strings.TrimSpace(string(filter.Layer))
	if layer != "" && filter.Layer != domain.MeasurementEdge && filter.Layer != domain.MeasurementUpstream {
		return domain.UsageBreakdownReport{}, conflict("usage breakdown layer")
	}
	report := domain.UsageBreakdownReport{
		From:         filter.From,
		To:           filter.To,
		PreviousFrom: filter.PreviousFrom,
		PreviousTo:   filter.PreviousTo,
		Dimension:    filter.Dimension,
		Metric:       filter.Metric,
		State:        "unavailable",
		Items:        []domain.UsageBreakdownItem{},
	}
	expectedKind := usageBreakdownKind(filter.Dimension)
	expectedSource := usageBreakdownSource(filter.Dimension)
	var eligibleSources int
	var hasSuccessfulCollection bool
	if err := p.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(bool_or(cs.last_success_at IS NOT NULL), false)
		FROM instances i
		JOIN collector_states cs
		  ON cs.instance_id = i.id
		 AND cs.stream = 'usage'
		WHERE i.kind = $3
		  AND ($1::uuid IS NULL OR i.id = $1)
		  AND ($2::text = '' OR i.measurement_layer = $2)
		  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
			SELECT 1
			FROM instance_relationships usage_authority
			WHERE usage_authority.relationship = 'manages'
			  AND usage_authority.enabled
			  AND usage_authority.target_instance_id = i.id
		  ))`, instanceID, layer, expectedKind).Scan(&eligibleSources, &hasSuccessfulCollection); err != nil {
		return domain.UsageBreakdownReport{}, postgresError("inspect usage breakdown sources", err)
	}
	if eligibleSources > 0 {
		report.AvailableMetrics = append([]string(nil), usageBreakdownMetrics(filter.Dimension)...)
	}
	rows, err := p.pool.Query(ctx, `
		WITH grouped AS (
			SELECT u.instance_id, i.name AS instance_name, i.kind,
				CASE $7::text
					WHEN 'model' THEN COALESCE(u.model, '')
					WHEN 'group' THEN COALESCE(u.dimensions->>'group', '')
					WHEN 'provider' THEN COALESCE(u.dimensions->>'provider', '')
					WHEN 'upstream_host' THEN COALESCE(u.dimensions->>'upstreamHost', '')
					WHEN 'api_key' THEN COALESCE(u.dimensions->>'apiKeyFingerprint', '')
					ELSE COALESCE(u.dimensions->>'channelExternalId', '')
				END AS dimension_value,
				count(*) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4) AS current_buckets,
				count(*) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6) AS previous_buckets,
				COALESCE(sum(u.requests) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint AS current_requests,
				COALESCE(sum(COALESCE(u.total_tokens, 0)) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint AS current_tokens,
				COALESCE(sum(u.cost_microunits) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint AS current_cost,
				COALESCE(sum(u.attempts) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint AS current_attempts,
				COALESCE(sum(u.successes) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint AS current_successes,
				COALESCE(sum(u.errors) FILTER (WHERE u.bucket_end > $3 AND u.bucket_start < $4), 0)::bigint AS current_errors,
				COALESCE(sum(u.requests) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint AS previous_requests,
				COALESCE(sum(COALESCE(u.total_tokens, 0)) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint AS previous_tokens,
				COALESCE(sum(u.cost_microunits) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint AS previous_cost,
				COALESCE(sum(u.attempts) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint AS previous_attempts,
				COALESCE(sum(u.successes) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint AS previous_successes,
				COALESCE(sum(u.errors) FILTER (WHERE u.bucket_end > $5 AND u.bucket_start < $6), 0)::bigint AS previous_errors,
				bool_or('requests' = ANY(u.available_metrics)) AS has_requests,
				bool_or('total_tokens' = ANY(u.available_metrics)) AS has_tokens,
				bool_or('cost_microunits' = ANY(u.available_metrics)) AS has_cost,
				bool_or('attempts' = ANY(u.available_metrics)) AS has_attempts,
				bool_or('successes' = ANY(u.available_metrics)) AS has_successes,
				bool_or('errors' = ANY(u.available_metrics)) AS has_errors
			FROM usage_buckets u
			JOIN instances i ON i.id = u.instance_id
			WHERE u.source_stream = $8
			  AND u.tenant_key IS NULL
			  AND i.kind = $9
			  AND ($1::uuid IS NULL OR u.instance_id = $1)
			  AND ($2::text = '' OR u.measurement_layer = $2)
			  AND ($1::uuid IS NOT NULL OR NOT EXISTS (
				SELECT 1
				FROM instance_relationships usage_authority
				WHERE usage_authority.relationship = 'manages'
				  AND usage_authority.enabled
				  AND usage_authority.target_instance_id = u.instance_id
			  ))
			  AND u.bucket_end > $5
			  AND u.bucket_start < $4
			  AND CASE $7::text
				WHEN 'channel' THEN btrim(COALESCE(u.dimensions->>'channelExternalId', '')) NOT IN ('', '0')
				WHEN 'model' THEN btrim(COALESCE(u.model, '')) <> ''
				WHEN 'group' THEN btrim(COALESCE(u.dimensions->>'group', '')) <> ''
				ELSE true
			  END
			GROUP BY u.instance_id, i.name, i.kind, dimension_value
		)
		SELECT grouped.instance_id::text, grouped.instance_name, grouped.kind,
			grouped.dimension_value, grouped.current_buckets, grouped.previous_buckets,
			grouped.current_requests, grouped.current_tokens, grouped.current_cost,
			grouped.current_attempts, grouped.current_successes, grouped.current_errors,
			grouped.previous_requests, grouped.previous_tokens, grouped.previous_cost,
			grouped.previous_attempts, grouped.previous_successes, grouped.previous_errors,
			grouped.has_requests, grouped.has_tokens, grouped.has_cost,
			grouped.has_attempts, grouped.has_successes, grouped.has_errors,
			COALESCE(resource.display_name, '')
		FROM grouped
		LEFT JOIN external_resources resource
		  ON $7::text = 'channel'
		 AND resource.instance_id = grouped.instance_id
		 AND resource.kind = 'channel'
		 AND resource.external_id = grouped.dimension_value
		ORDER BY grouped.instance_name, grouped.dimension_value`,
		instanceID,
		layer,
		filter.From,
		filter.To,
		filter.PreviousFrom,
		filter.PreviousTo,
		filter.Dimension,
		expectedSource,
		expectedKind,
	)
	if err != nil {
		return domain.UsageBreakdownReport{}, postgresError("aggregate usage breakdown", err)
	}
	hasCurrentData := false
	for rows.Next() {
		var item domain.UsageBreakdownItem
		var kind string
		var hasRequests bool
		var hasTokens bool
		var hasCost bool
		var hasAttempts bool
		var hasSuccesses bool
		var hasErrors bool
		if err := rows.Scan(
			&item.InstanceID,
			&item.InstanceName,
			&kind,
			&item.DimensionValue,
			&item.CurrentBuckets,
			&item.PreviousBuckets,
			&item.Current.Requests,
			&item.Current.TotalTokens,
			&item.Current.CostMicrounits,
			&item.Current.Attempts,
			&item.Current.Successes,
			&item.Current.Errors,
			&item.Previous.Requests,
			&item.Previous.TotalTokens,
			&item.Previous.CostMicrounits,
			&item.Previous.Attempts,
			&item.Previous.Successes,
			&item.Previous.Errors,
			&hasRequests,
			&hasTokens,
			&hasCost,
			&hasAttempts,
			&hasSuccesses,
			&hasErrors,
			&item.Label,
		); err != nil {
			rows.Close()
			return domain.UsageBreakdownReport{}, postgresError("scan usage breakdown", err)
		}
		item.Kind = domain.PlatformKind(kind)
		if hasRequests {
			item.AvailableMetrics = append(item.AvailableMetrics, "requests")
		}
		if hasTokens {
			item.AvailableMetrics = append(item.AvailableMetrics, "total_tokens")
		}
		if hasCost {
			item.AvailableMetrics = append(item.AvailableMetrics, "cost_microunits")
		}
		if hasAttempts {
			item.AvailableMetrics = append(item.AvailableMetrics, "attempts")
		}
		if hasSuccesses {
			item.AvailableMetrics = append(item.AvailableMetrics, "successes")
		}
		if hasErrors {
			item.AvailableMetrics = append(item.AvailableMetrics, "errors")
		}
		if item.CurrentBuckets > 0 {
			hasCurrentData = true
		}
		report.Items = append(report.Items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return domain.UsageBreakdownReport{}, postgresError("aggregate usage breakdown", err)
	}
	rows.Close()
	switch {
	case hasCurrentData:
		report.State = "available"
	case hasSuccessfulCollection:
		report.State = "supported_no_data"
	}
	finalizeUsageBreakdown(&report, filter)
	return report, nil
}
