package store

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func upsertRequestObservations(ctx context.Context, tx pgx.Tx, instanceID pgtype.UUID, observations []domain.RequestObservation) (int, error) {
	if len(observations) == 0 {
		return 0, nil
	}
	batch := &pgx.Batch{}
	for _, observation := range observations {
		dimensions, err := json.Marshal(nonNilMap(observation.Dimensions))
		if err != nil {
			return 0, conflict("encode request observation dimensions")
		}
		batch.Queue(`
			INSERT INTO request_observations (
				instance_id, source, source_key, occurred_at, outcome,
				status_code, error_class, error_code, classification_confidence,
				latency_ms, ttft_ms, model, channel_key, account_key, group_key,
				tenant_key, credential_key, charge_microunits, cost_microunits, currency,
				request_fingerprint, upstream_fingerprint,
				input_tokens, output_tokens, dimensions
			) VALUES (
				$1, $2, $3, $4, $5,
				NULLIF($6, 0), $7, NULLIF($8, ''), $9,
				$10, $11, NULLIF($12, ''), NULLIF($13, ''), NULLIF($14, ''), NULLIF($15, ''),
				NULLIF($16, ''), NULLIF($17, ''), $18, $19, NULLIF($20, ''),
				NULLIF($21, ''), NULLIF($22, ''),
				$23, $24, $25::jsonb
			)
			ON CONFLICT (instance_id, source, source_key) DO UPDATE
			SET occurred_at = EXCLUDED.occurred_at,
				outcome = EXCLUDED.outcome,
				status_code = EXCLUDED.status_code,
				error_class = EXCLUDED.error_class,
				error_code = EXCLUDED.error_code,
				classification_confidence = EXCLUDED.classification_confidence,
				latency_ms = EXCLUDED.latency_ms,
				ttft_ms = EXCLUDED.ttft_ms,
				model = EXCLUDED.model,
				channel_key = EXCLUDED.channel_key,
				account_key = EXCLUDED.account_key,
				group_key = EXCLUDED.group_key,
				tenant_key = EXCLUDED.tenant_key,
				credential_key = EXCLUDED.credential_key,
				charge_microunits = EXCLUDED.charge_microunits,
				cost_microunits = EXCLUDED.cost_microunits,
				currency = EXCLUDED.currency,
				request_fingerprint = EXCLUDED.request_fingerprint,
				upstream_fingerprint = EXCLUDED.upstream_fingerprint,
				input_tokens = EXCLUDED.input_tokens,
				output_tokens = EXCLUDED.output_tokens,
				dimensions = EXCLUDED.dimensions`,
			instanceID, observation.Source, observation.SourceKey, observation.OccurredAt, observation.Outcome,
			observation.StatusCode, observation.ErrorClass, observation.ErrorCode, observation.ClassificationConfidence,
			observation.LatencyMS, observation.TTFTMS, observation.Model, observation.Channel, observation.Account, observation.Group,
			observation.TenantKey, observation.CredentialKey, observation.ChargeMicrounits, observation.CostMicrounits, observation.Currency,
			observation.RequestFingerprint, observation.UpstreamFingerprint,
			observation.InputTokens, observation.OutputTokens, string(dimensions),
		)
	}
	results := tx.SendBatch(ctx, batch)
	for range observations {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return 0, postgresError("upsert request observations", err)
		}
	}
	if err := results.Close(); err != nil {
		return 0, postgresError("upsert request observations", err)
	}
	return len(observations), nil
}

func (p *Postgres) ListRequestObservations(ctx context.Context, filter domain.RequestObservationFilter) ([]domain.RequestObservation, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list request observations")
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
		SELECT ro.id, ro.instance_id::text, i.name, i.kind, i.measurement_layer,
			ro.source, ro.source_key, ro.occurred_at, ro.outcome,
			ro.status_code, ro.error_class, COALESCE(ro.error_code, ''), ro.classification_confidence,
			ro.latency_ms, ro.ttft_ms, COALESCE(ro.model, ''), COALESCE(ro.channel_key, ''),
			COALESCE(ro.account_key, ''), COALESCE(ro.group_key, ''),
			COALESCE(ro.tenant_key, ''), COALESCE(ro.credential_key, ''),
			ro.charge_microunits::bigint, ro.cost_microunits::bigint, COALESCE(ro.currency, ''),
			COALESCE(ro.request_fingerprint, ''), COALESCE(ro.upstream_fingerprint, ''),
			ro.input_tokens, ro.output_tokens, ro.dimensions
		FROM request_observations ro
		JOIN instances i ON i.id = ro.instance_id
		WHERE ro.occurred_at >= $1
		  AND ro.occurred_at < $2
		  AND ($3::uuid IS NULL OR ro.instance_id = $3)
		ORDER BY ro.occurred_at, ro.id`, filter.From, filter.To, instanceID)
	if err != nil {
		return nil, postgresError("list request observations", err)
	}
	defer rows.Close()
	result := make([]domain.RequestObservation, 0)
	for rows.Next() {
		var observation domain.RequestObservation
		var status pgtype.Int4
		var latency pgtype.Int8
		var ttft pgtype.Int8
		var charge pgtype.Int8
		var cost pgtype.Int8
		var dimensions []byte
		if err := rows.Scan(
			&observation.ID, &observation.InstanceID, &observation.InstanceName, &observation.Kind, &observation.MeasurementLayer,
			&observation.Source, &observation.SourceKey, &observation.OccurredAt, &observation.Outcome,
			&status, &observation.ErrorClass, &observation.ErrorCode, &observation.ClassificationConfidence,
			&latency, &ttft, &observation.Model, &observation.Channel, &observation.Account, &observation.Group,
			&observation.TenantKey, &observation.CredentialKey, &charge, &cost, &observation.Currency,
			&observation.RequestFingerprint, &observation.UpstreamFingerprint,
			&observation.InputTokens, &observation.OutputTokens, &dimensions,
		); err != nil {
			return nil, postgresError("scan request observation", err)
		}
		if status.Valid {
			observation.StatusCode = int(status.Int32)
		}
		if latency.Valid {
			value := latency.Int64
			observation.LatencyMS = &value
		}
		if ttft.Valid {
			value := ttft.Int64
			observation.TTFTMS = &value
		}
		if charge.Valid {
			value := charge.Int64
			observation.ChargeMicrounits = &value
		}
		if cost.Valid {
			value := cost.Int64
			observation.CostMicrounits = &value
		}
		if err := json.Unmarshal(dimensions, &observation.Dimensions); err != nil {
			return nil, postgresError("decode request observation dimensions", err)
		}
		result = append(result, observation)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate request observations", err)
	}
	return result, nil
}

func (p *Postgres) ListRequestRollups(ctx context.Context, filter domain.RequestObservationFilter) ([]domain.RequestRollupHourly, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list request rollups")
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
		SELECT rollup.instance_id::text, instance.name, instance.kind, instance.measurement_layer,
			rollup.source, rollup.bucket_start, rollup.requests, rollup.successes,
			rollup.errors, rollup.unknowns, rollup.latency_samples,
			rollup.latency_histogram, rollup.error_class_counts
		FROM request_rollups_hourly rollup
		JOIN instances instance ON instance.id = rollup.instance_id
		WHERE rollup.bucket_start >= CASE
			WHEN $1::timestamptz = date_trunc('hour', $1::timestamptz) THEN $1::timestamptz
			ELSE date_trunc('hour', $1::timestamptz) + interval '1 hour'
		  END
		  AND rollup.bucket_start + interval '1 hour' <= $2
		  AND ($3::uuid IS NULL OR rollup.instance_id = $3)
		ORDER BY rollup.bucket_start, rollup.instance_id, rollup.source`, filter.From, filter.To, instanceID)
	if err != nil {
		return nil, postgresError("list request rollups", err)
	}
	defer rows.Close()
	result := make([]domain.RequestRollupHourly, 0)
	for rows.Next() {
		var rollup domain.RequestRollupHourly
		if err := rows.Scan(
			&rollup.InstanceID, &rollup.InstanceName, &rollup.Kind, &rollup.MeasurementLayer,
			&rollup.Source, &rollup.BucketStart, &rollup.Requests, &rollup.Successes,
			&rollup.Errors, &rollup.Unknowns, &rollup.LatencySamples,
			&rollup.LatencyHistogram, &rollup.ErrorClassCounts,
		); err != nil {
			return nil, postgresError("scan request rollup", err)
		}
		result = append(result, rollup)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate request rollups", err)
	}
	return result, nil
}

func (p *Postgres) GetSLOPolicy(ctx context.Context) (domain.SLOPolicy, error) {
	if p == nil || p.pool == nil {
		return domain.SLOPolicy{}, unavailable("get SLO policy")
	}
	var policy domain.SLOPolicy
	err := p.pool.QueryRow(ctx, `
		SELECT id, name, target_percent::double precision, latency_objective_ms,
			window_days, provisional, updated_at
		FROM slo_policies
		WHERE id = 'global'`).Scan(
		&policy.ID, &policy.Name, &policy.TargetPercent, &policy.LatencyObjectiveMS,
		&policy.WindowDays, &policy.Provisional, &policy.UpdatedAt,
	)
	if err != nil {
		return domain.SLOPolicy{}, postgresError("get SLO policy", err)
	}
	return policy, nil
}

func (p *Postgres) UpdateSLOPolicy(ctx context.Context, policy domain.SLOPolicy) (domain.SLOPolicy, error) {
	if p == nil || p.pool == nil {
		return domain.SLOPolicy{}, unavailable("update SLO policy")
	}
	policy.ID = "global"
	policy.Provisional = false
	err := p.pool.QueryRow(ctx, `
		UPDATE slo_policies
		SET name = $2,
			target_percent = $3,
			latency_objective_ms = $4,
			window_days = $5,
			provisional = false,
			updated_at = $6
		WHERE id = $1
		RETURNING id, name, target_percent::double precision, latency_objective_ms,
			window_days, provisional, updated_at`,
		policy.ID, policy.Name, policy.TargetPercent, policy.LatencyObjectiveMS,
		policy.WindowDays, policy.UpdatedAt,
	).Scan(
		&policy.ID, &policy.Name, &policy.TargetPercent, &policy.LatencyObjectiveMS,
		&policy.WindowDays, &policy.Provisional, &policy.UpdatedAt,
	)
	if err != nil {
		return domain.SLOPolicy{}, postgresError("update SLO policy", err)
	}
	return policy, nil
}
