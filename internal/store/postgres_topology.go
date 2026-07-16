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

const topologyRelationColumns = `
	ir.id::text, ir.relationship,
	ir.source_instance_id::text, source.name, source.kind,
	COALESCE(ir.source_resource_id::text, ''), COALESCE(resource.display_name, ''), COALESCE(resource.kind, ''),
	ir.target_instance_id::text, target.name, target.kind,
	ir.enabled, ir.traffic_share_percent::double precision, ir.notes,
	ir.created_at, ir.updated_at`

func (p *Postgres) ListTopologyRelations(ctx context.Context) ([]domain.TopologyRelation, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list topology relations")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+topologyRelationColumns+`
		FROM instance_relationships ir
		JOIN instances source ON source.id = ir.source_instance_id
		JOIN instances target ON target.id = ir.target_instance_id
		LEFT JOIN external_resources resource ON resource.id = ir.source_resource_id
		ORDER BY ir.relationship, source.name, resource.display_name NULLS FIRST, target.name, ir.id`)
	if err != nil {
		return nil, postgresError("list topology relations", err)
	}
	defer rows.Close()
	result := make([]domain.TopologyRelation, 0)
	for rows.Next() {
		relation, err := scanTopologyRelation(rows)
		if err != nil {
			return nil, postgresError("scan topology relation", err)
		}
		result = append(result, relation)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate topology relations", err)
	}
	return result, nil
}

func (p *Postgres) GetTopologyRelation(ctx context.Context, id string) (domain.TopologyRelation, error) {
	if p == nil || p.pool == nil {
		return domain.TopologyRelation{}, unavailable("get topology relation")
	}
	relationID, err := lookupUUID(id)
	if err != nil {
		return domain.TopologyRelation{}, err
	}
	return p.getTopologyRelation(ctx, relationID)
}

func (p *Postgres) CreateTopologyRelation(ctx context.Context, relation domain.TopologyRelation) (domain.TopologyRelation, error) {
	if p == nil || p.pool == nil {
		return domain.TopologyRelation{}, unavailable("create topology relation")
	}
	id, err := createUUID(relation.ID)
	if err != nil {
		return domain.TopologyRelation{}, err
	}
	source, err := lookupUUID(relation.SourceInstanceID)
	if err != nil {
		return domain.TopologyRelation{}, err
	}
	target, err := lookupUUID(relation.TargetInstanceID)
	if err != nil {
		return domain.TopologyRelation{}, err
	}
	var sourceResource any
	if relation.SourceResourceID != "" {
		value, err := lookupUUID(relation.SourceResourceID)
		if err != nil {
			return domain.TopologyRelation{}, err
		}
		sourceResource = value
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO instance_relationships (
			id, source_instance_id, target_instance_id, relationship, source_resource_id,
			enabled, traffic_share_percent, notes, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)`,
		id, source, target, relation.Type, sourceResource, relation.Enabled,
		relation.TrafficSharePercent, relation.Notes, relation.CreatedAt)
	if err != nil {
		return domain.TopologyRelation{}, postgresError("create topology relation", err)
	}
	return p.getTopologyRelation(ctx, id)
}

func (p *Postgres) UpdateTopologyRelation(ctx context.Context, relation domain.TopologyRelation) (domain.TopologyRelation, error) {
	if p == nil || p.pool == nil {
		return domain.TopologyRelation{}, unavailable("update topology relation")
	}
	id, err := lookupUUID(relation.ID)
	if err != nil {
		return domain.TopologyRelation{}, err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE instance_relationships
		SET enabled = $2,
			traffic_share_percent = $3,
			notes = $4,
			updated_at = $5
		WHERE id = $1`, id, relation.Enabled, relation.TrafficSharePercent, relation.Notes, relation.UpdatedAt)
	if err != nil {
		return domain.TopologyRelation{}, postgresError("update topology relation", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.TopologyRelation{}, notFound("topology relation")
	}
	return p.getTopologyRelation(ctx, id)
}

func (p *Postgres) DeleteTopologyRelation(ctx context.Context, id string) error {
	if p == nil || p.pool == nil {
		return unavailable("delete topology relation")
	}
	relationID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM instance_relationships WHERE id = $1`, relationID)
	if err != nil {
		return postgresError("delete topology relation", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("topology relation")
	}
	return nil
}

func (p *Postgres) GetTopologySnapshot(ctx context.Context, filter domain.TopologyFilter) (domain.TopologySnapshot, error) {
	if p == nil || p.pool == nil {
		return domain.TopologySnapshot{}, unavailable("get topology snapshot")
	}
	instances, err := p.ListInstances(ctx)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	relations, err := p.ListTopologyRelations(ctx)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	streams, err := p.ListCollectionStreams(ctx, domain.CollectionStreamFilter{})
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	channels, err := p.listTopologyChannels(ctx, streams)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	capacities, err := p.listTopologyCapacities(ctx)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	usage, err := p.listTopologyUsage(ctx, filter)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	return domain.TopologySnapshot{
		Instances: instances, Relations: relations, EdgeChannels: channels,
		Capacities: capacities, Streams: streams, Usage: usage,
	}, nil
}

func (p *Postgres) getTopologyRelation(ctx context.Context, id pgtype.UUID) (domain.TopologyRelation, error) {
	relation, err := scanTopologyRelation(p.pool.QueryRow(ctx, `
		SELECT `+topologyRelationColumns+`
		FROM instance_relationships ir
		JOIN instances source ON source.id = ir.source_instance_id
		JOIN instances target ON target.id = ir.target_instance_id
		LEFT JOIN external_resources resource ON resource.id = ir.source_resource_id
		WHERE ir.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TopologyRelation{}, notFound("topology relation")
	}
	if err != nil {
		return domain.TopologyRelation{}, postgresError("get topology relation", err)
	}
	return relation, nil
}

func scanTopologyRelation(row rowScanner) (domain.TopologyRelation, error) {
	var relation domain.TopologyRelation
	var sourceKind, targetKind string
	err := row.Scan(
		&relation.ID, &relation.Type,
		&relation.SourceInstanceID, &relation.SourceInstanceName, &sourceKind,
		&relation.SourceResourceID, &relation.SourceResourceName, &relation.SourceResourceKind,
		&relation.TargetInstanceID, &relation.TargetInstanceName, &targetKind,
		&relation.Enabled, &relation.TrafficSharePercent, &relation.Notes,
		&relation.CreatedAt, &relation.UpdatedAt,
	)
	relation.SourceKind = domain.PlatformKind(sourceKind)
	relation.TargetKind = domain.PlatformKind(targetKind)
	return relation, err
}

func (p *Postgres) listTopologyChannels(ctx context.Context, streams []domain.CollectionStreamStatus) ([]domain.ExternalResource, error) {
	streamByInstance := make(map[string]*domain.CollectionStreamStatus)
	for index := range streams {
		if streams[index].Stream == domain.CollectionStreamResources {
			value := streams[index]
			streamByInstance[value.InstanceID] = &value
		}
	}
	rows, err := p.pool.Query(ctx, `
		SELECT er.id::text, er.instance_id::text, er.kind, er.external_id, er.display_name,
			COALESCE(er.status, ''), er.attributes, er.first_seen_at, er.last_seen_at
		FROM external_resources er
		JOIN instances i ON i.id = er.instance_id
		WHERE i.kind = 'newapi'
		  AND er.kind = 'channel'
		  AND er.deleted_at IS NULL
		ORDER BY i.name, lower(er.display_name), er.id`)
	if err != nil {
		return nil, postgresError("list topology channels", err)
	}
	defer rows.Close()
	result := make([]domain.ExternalResource, 0)
	for rows.Next() {
		var resource domain.ExternalResource
		var attributes []byte
		if err := rows.Scan(
			&resource.ID, &resource.InstanceID, &resource.Kind, &resource.ExternalID,
			&resource.DisplayName, &resource.Status, &attributes, &resource.FirstSeenAt, &resource.LastSeenAt,
		); err != nil {
			return nil, postgresError("scan topology channel", err)
		}
		if err := json.Unmarshal(attributes, &resource.Attributes); err != nil {
			return nil, unavailable("decode topology channel attributes")
		}
		resource.Assessment = assessResource(resource, streamByInstance[resource.InstanceID], time.Now().UTC())
		result = append(result, resource)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate topology channels", err)
	}
	return result, nil
}

func (p *Postgres) listTopologyCapacities(ctx context.Context) ([]domain.TopologyCapacity, error) {
	rows, err := p.pool.Query(ctx, `
		WITH resource_state AS (
			SELECT er.instance_id, er.kind,
				CASE
					WHEN er.kind = 'channel' THEN lower(COALESCE(er.status, '')) = 'enabled'
						AND NOT (jsonb_typeof(er.attributes->'enabled') = 'boolean' AND NOT (er.attributes->>'enabled')::boolean)
					WHEN er.kind = 'account' THEN lower(COALESCE(er.status, '')) = 'active'
						AND NOT (jsonb_typeof(er.attributes->'schedulable') = 'boolean' AND NOT (er.attributes->>'schedulable')::boolean)
					WHEN er.kind = 'auth_file' THEN lower(COALESCE(er.status, '')) IN ('active', 'refreshing')
						AND NOT (jsonb_typeof(er.attributes->'available') = 'boolean' AND NOT (er.attributes->>'available')::boolean)
						AND NOT (jsonb_typeof(er.attributes->'disabled') = 'boolean' AND (er.attributes->>'disabled')::boolean)
						AND NOT (jsonb_typeof(er.attributes->'unavailable') = 'boolean' AND (er.attributes->>'unavailable')::boolean)
					ELSE lower(COALESCE(er.status, '')) IN ('active', 'enabled', 'healthy', 'available')
				END AS available,
				CASE
					WHEN er.kind = 'channel' THEN lower(COALESCE(er.status, '')) IN ('disabled', 'auto_disabled')
						OR (jsonb_typeof(er.attributes->'enabled') = 'boolean' AND NOT (er.attributes->>'enabled')::boolean)
					WHEN er.kind = 'account' THEN (COALESCE(er.status, '') <> '' AND lower(er.status) <> 'active')
						OR (jsonb_typeof(er.attributes->'schedulable') = 'boolean' AND NOT (er.attributes->>'schedulable')::boolean)
					WHEN er.kind = 'auth_file' THEN (COALESCE(er.status, '') <> '' AND lower(er.status) NOT IN ('active', 'refreshing'))
						OR (jsonb_typeof(er.attributes->'available') = 'boolean' AND NOT (er.attributes->>'available')::boolean)
						OR (jsonb_typeof(er.attributes->'disabled') = 'boolean' AND (er.attributes->>'disabled')::boolean)
						OR (jsonb_typeof(er.attributes->'unavailable') = 'boolean' AND (er.attributes->>'unavailable')::boolean)
					ELSE lower(COALESCE(er.status, '')) IN ('disabled', 'auto_disabled', 'down', 'failed', 'error', 'unavailable', 'expired')
				END AS unavailable,
				CASE WHEN jsonb_typeof(er.attributes->'recentFailed') = 'number'
					THEN (er.attributes->>'recentFailed')::numeric > 0 ELSE false END AS recent_failures
			FROM external_resources er
			WHERE er.deleted_at IS NULL
		)
		SELECT i.id::text, i.name, i.kind,
			COALESCE(array_agg(DISTINCT state.kind ORDER BY state.kind) FILTER (WHERE state.kind IS NOT NULL), '{}'::text[]),
			count(state.kind)::int,
			count(*) FILTER (WHERE state.available)::int,
			count(*) FILTER (WHERE state.unavailable)::int,
			count(*) FILTER (WHERE NOT state.available AND NOT state.unavailable)::int,
			count(*) FILTER (WHERE state.unavailable OR state.recent_failures)::int
		FROM instances i
		LEFT JOIN resource_state state ON state.instance_id = i.id
		WHERE i.measurement_layer = 'upstream'
		GROUP BY i.id, i.name, i.kind
		ORDER BY i.name, i.id`)
	if err != nil {
		return nil, postgresError("list topology capacities", err)
	}
	defer rows.Close()
	result := make([]domain.TopologyCapacity, 0)
	for rows.Next() {
		var capacity domain.TopologyCapacity
		var kind string
		if err := rows.Scan(
			&capacity.InstanceID, &capacity.InstanceName, &kind, &capacity.ResourceKinds,
			&capacity.TotalResources, &capacity.AvailableResources, &capacity.UnavailableResources,
			&capacity.UnknownResources, &capacity.AttentionResources,
		); err != nil {
			return nil, postgresError("scan topology capacity", err)
		}
		capacity.Kind = domain.PlatformKind(kind)
		result = append(result, capacity)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate topology capacities", err)
	}
	return result, nil
}

func (p *Postgres) listTopologyUsage(ctx context.Context, filter domain.TopologyFilter) ([]domain.TopologyUsageSlice, error) {
	rows, err := p.pool.Query(ctx, `
		WITH usage_scope AS (
			SELECT u.instance_id, NULL::uuid AS resource_id, u.measurement_layer,
				u.requests, u.attempts, u.successes, u.errors,
				u.input_tokens, u.output_tokens, u.cached_tokens,
				COALESCE(u.total_tokens, COALESCE(u.input_tokens, 0) + COALESCE(u.output_tokens, 0) + COALESCE(u.cached_tokens, 0)) AS total_tokens,
				u.cost_microunits, u.available_metrics, u.bucket_end
			FROM usage_buckets u
			WHERE u.bucket_end > $1 AND u.bucket_start < $2
			  AND u.tenant_key IS NULL
			  AND u.source_stream <> 'usage_dimensions'
			  AND u.model IS NULL AND u.resource_id IS NULL
			UNION ALL
			SELECT u.instance_id, er.id AS resource_id, u.measurement_layer,
				u.requests, u.attempts, u.successes, u.errors,
				u.input_tokens, u.output_tokens, u.cached_tokens,
				COALESCE(u.total_tokens, COALESCE(u.input_tokens, 0) + COALESCE(u.output_tokens, 0) + COALESCE(u.cached_tokens, 0)) AS total_tokens,
				u.cost_microunits, u.available_metrics, u.bucket_end
			FROM usage_buckets u
			JOIN external_resources er
			  ON er.instance_id = u.instance_id
			 AND er.kind = 'channel'
			 AND er.deleted_at IS NULL
			 AND er.external_id = u.dimensions->>'channelExternalId'
			WHERE u.bucket_end > $1 AND u.bucket_start < $2
			  AND u.tenant_key IS NULL
			  AND u.source_stream = 'usage_dimensions'
		)
		SELECT instance_id::text, COALESCE(resource_id::text, ''), measurement_layer,
			COALESCE(sum(requests), 0)::bigint, COALESCE(sum(attempts), 0)::bigint,
			COALESCE(sum(successes), 0)::bigint, COALESCE(sum(errors), 0)::bigint,
			COALESCE(sum(input_tokens), 0)::bigint, COALESCE(sum(output_tokens), 0)::bigint,
			COALESCE(sum(cached_tokens), 0)::bigint, COALESCE(sum(total_tokens), 0)::bigint,
			COALESCE(sum(cost_microunits), 0)::bigint,
			bool_or('requests' = ANY(available_metrics)),
			bool_or('attempts' = ANY(available_metrics)),
			bool_or('successes' = ANY(available_metrics)),
			bool_or('errors' = ANY(available_metrics)),
			bool_or('total_tokens' = ANY(available_metrics)),
			bool_or('cost_microunits' = ANY(available_metrics)),
			count(*)::int, max(bucket_end)
		FROM usage_scope
		GROUP BY instance_id, resource_id, measurement_layer
		ORDER BY instance_id, resource_id NULLS FIRST`, filter.From, filter.To)
	if err != nil {
		return nil, postgresError("list topology usage", err)
	}
	defer rows.Close()
	result := make([]domain.TopologyUsageSlice, 0)
	for rows.Next() {
		var item domain.TopologyUsageSlice
		var layer string
		var hasRequests, hasAttempts, hasSuccesses, hasErrors, hasTokens, hasCost bool
		var lastBucket pgtype.Timestamptz
		if err := rows.Scan(
			&item.InstanceID, &item.ResourceID, &layer,
			&item.Metrics.Requests, &item.Metrics.Attempts, &item.Metrics.Successes, &item.Metrics.Errors,
			&item.Metrics.InputTokens, &item.Metrics.OutputTokens, &item.Metrics.CachedTokens,
			&item.Metrics.TotalTokens, &item.Metrics.CostMicrounits,
			&hasRequests, &hasAttempts, &hasSuccesses, &hasErrors, &hasTokens, &hasCost,
			&item.BucketCount, &lastBucket,
		); err != nil {
			return nil, postgresError("scan topology usage", err)
		}
		item.Layer = domain.MeasurementLayer(layer)
		metricFlags := []struct {
			name string
			has  bool
		}{{"requests", hasRequests}, {"attempts", hasAttempts}, {"successes", hasSuccesses}, {"errors", hasErrors}, {"total_tokens", hasTokens}, {"cost_microunits", hasCost}}
		for _, metric := range metricFlags {
			if metric.has {
				item.AvailableMetrics = append(item.AvailableMetrics, metric.name)
			}
		}
		if lastBucket.Valid {
			value := lastBucket.Time
			item.LastBucketAt = &value
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate topology usage", err)
	}
	return result, nil
}

func sortedUniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			seen[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
