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

const configSnapshotColumns = `
	cs.id::text, cs.instance_id::text, i.name, cs.platform,
	cs.resource_id::text, er.display_name, cs.resource_kind, cs.form_id,
	cs.source, cs.values, cs.checksum, cs.field_coverage, cs.missing_fields,
	cs.observed_at, cs.created_at`

func (p *Postgres) CaptureConfigSnapshots(ctx context.Context, instanceID, source string, at time.Time) ([]domain.ConfigSnapshot, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("capture config snapshots")
	}
	instanceUUID, err := nullableGovernanceUUID(instanceID)
	if err != nil {
		return nil, err
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "collection"
	}
	at = nonZeroTime(at)
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, postgresError("begin config snapshot capture", err)
	}
	defer rollback(tx)
	rows, err := tx.Query(ctx, `
		SELECT i.id::text, i.name, i.kind,
			er.id::text, er.kind, er.external_id, er.display_name,
			COALESCE(er.status, ''), er.attributes, er.first_seen_at, er.last_seen_at, er.deleted_at
		FROM instances i
		JOIN external_resources er ON er.instance_id = i.id
		WHERE ($1::uuid IS NULL OR i.id = $1)
		  AND er.deleted_at IS NULL
		ORDER BY i.id, er.id`, instanceUUID)
	if err != nil {
		return nil, postgresError("list config snapshot resources", err)
	}
	type record struct {
		instance domain.Instance
		resource domain.ExternalResource
	}
	records := make([]record, 0)
	for rows.Next() {
		var item record
		var kind string
		var attributes []byte
		var deletedAt pgtype.Timestamptz
		if err := rows.Scan(
			&item.instance.ID, &item.instance.Name, &kind,
			&item.resource.ID, &item.resource.Kind, &item.resource.ExternalID, &item.resource.DisplayName,
			&item.resource.Status, &attributes, &item.resource.FirstSeenAt, &item.resource.LastSeenAt, &deletedAt,
		); err != nil {
			rows.Close()
			return nil, postgresError("scan config snapshot resource", err)
		}
		item.instance.Kind = domain.PlatformKind(kind)
		item.resource.InstanceID = item.instance.ID
		if err := json.Unmarshal(attributes, &item.resource.Attributes); err != nil {
			rows.Close()
			return nil, unavailable("decode config snapshot attributes")
		}
		records = append(records, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, postgresError("iterate config snapshot resources", err)
	}
	rows.Close()

	created := make([]domain.ConfigSnapshot, 0)
	for _, record := range records {
		for _, target := range configTargetsForResource(record.instance, record.resource) {
			valuesJSON, _ := json.Marshal(target.Values)
			checksum := governanceChecksum(target.Values)
			previous, previousErr := getLatestConfigSnapshot(ctx, tx, record.resource.ID, target.FormID)
			if previousErr != nil && !errors.Is(previousErr, ErrNotFound) {
				return nil, previousErr
			}
			if previousErr == nil && previous.Checksum == checksum && at.Sub(previous.ObservedAt) < unchangedConfigSnapshotInterval {
				continue
			}
			var snapshot domain.ConfigSnapshot
			err = tx.QueryRow(ctx, `
				INSERT INTO config_snapshots (
					id, instance_id, resource_id, platform, resource_kind, form_id,
					source, values, checksum, field_coverage, missing_fields, observed_at, created_at
				)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
				RETURNING id::text`, mustLookupUUID(record.instance.ID), mustLookupUUID(record.resource.ID),
				record.instance.Kind, target.ResourceKind, target.FormID, source, string(valuesJSON), checksum,
				target.FieldCoverage, target.MissingFields, at).Scan(&snapshot.ID)
			if err != nil {
				return nil, postgresError("insert config snapshot", err)
			}
			snapshot.InstanceID, snapshot.InstanceName, snapshot.Platform = record.instance.ID, record.instance.Name, record.instance.Kind
			snapshot.ResourceID, snapshot.ResourceName, snapshot.ResourceKind = record.resource.ID, target.ResourceName, target.ResourceKind
			snapshot.FormID, snapshot.Source, snapshot.Values, snapshot.Checksum = target.FormID, source, normalizeGovernanceMap(target.Values), checksum
			snapshot.FieldCoverage, snapshot.MissingFields = append([]string(nil), target.FieldCoverage...), append([]string(nil), target.MissingFields...)
			snapshot.ObservedAt, snapshot.CreatedAt = at, at
			if previousErr == nil {
				for _, diff := range buildConfigDiffs(snapshot, previous) {
					beforeJSON, _ := json.Marshal(diff.BeforeValue)
					afterJSON, _ := json.Marshal(diff.AfterValue)
					if _, err := tx.Exec(ctx, `
						INSERT INTO config_snapshot_diffs (
							snapshot_id, previous_snapshot_id, field_path, change_type,
							before_value, after_value, detected_at
						)
						VALUES ($1, $2, $3, $4, $5, $6, $7)`,
						mustLookupUUID(snapshot.ID), mustLookupUUID(previous.ID), diff.FieldPath,
						diff.ChangeType, string(beforeJSON), string(afterJSON), at); err != nil {
						return nil, postgresError("insert config snapshot diff", err)
					}
				}
			}
			created = append(created, snapshot)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, postgresError("commit config snapshot capture", err)
	}
	return created, nil
}

func (p *Postgres) ListConfigSnapshots(ctx context.Context, filter domain.ConfigSnapshotFilter) ([]domain.ConfigSnapshot, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list config snapshots")
	}
	instanceID, err := nullableGovernanceUUID(filter.InstanceID)
	if err != nil {
		return nil, err
	}
	resourceID, err := nullableGovernanceUUID(filter.ResourceID)
	if err != nil {
		return nil, err
	}
	limit := normalizedGovernanceLimit(filter.Limit)
	rows, err := p.pool.Query(ctx, `
		SELECT `+configSnapshotColumns+`
		FROM config_snapshots cs
		JOIN instances i ON i.id = cs.instance_id
		JOIN external_resources er ON er.id = cs.resource_id
		WHERE ($1::uuid IS NULL OR cs.instance_id = $1)
		  AND ($2::uuid IS NULL OR cs.resource_id = $2)
		  AND ($3::text = '' OR cs.form_id = $3)
		ORDER BY cs.observed_at DESC, cs.id DESC
		LIMIT $4`, instanceID, resourceID, strings.TrimSpace(filter.FormID), limit)
	if err != nil {
		return nil, postgresError("list config snapshots", err)
	}
	defer rows.Close()
	result := make([]domain.ConfigSnapshot, 0)
	for rows.Next() {
		value, err := scanConfigSnapshot(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate config snapshots", err)
	}
	return result, nil
}

func (p *Postgres) ListConfigSnapshotDiffs(ctx context.Context, snapshotID string) ([]domain.ConfigSnapshotDiff, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list config snapshot diffs")
	}
	id, err := lookupUUID(snapshotID)
	if err != nil {
		return nil, err
	}
	var exists bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM config_snapshots WHERE id = $1)`, id).Scan(&exists); err != nil {
		return nil, postgresError("check config snapshot", err)
	}
	if !exists {
		return nil, notFound("config snapshot")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, snapshot_id::text, COALESCE(previous_snapshot_id::text, ''),
			field_path, change_type, before_value, after_value, detected_at
		FROM config_snapshot_diffs WHERE snapshot_id = $1 ORDER BY field_path`, id)
	if err != nil {
		return nil, postgresError("list config snapshot diffs", err)
	}
	defer rows.Close()
	result := make([]domain.ConfigSnapshotDiff, 0)
	for rows.Next() {
		var value domain.ConfigSnapshotDiff
		var beforeJSON, afterJSON []byte
		if err := rows.Scan(&value.ID, &value.SnapshotID, &value.PreviousSnapshotID, &value.FieldPath, &value.ChangeType, &beforeJSON, &afterJSON, &value.DetectedAt); err != nil {
			return nil, postgresError("scan config snapshot diff", err)
		}
		if err := json.Unmarshal(beforeJSON, &value.BeforeValue); err != nil {
			return nil, unavailable("decode config snapshot before value")
		}
		if err := json.Unmarshal(afterJSON, &value.AfterValue); err != nil {
			return nil, unavailable("decode config snapshot after value")
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate config snapshot diffs", err)
	}
	return result, nil
}

func (p *Postgres) ListDesiredStateTemplates(ctx context.Context) ([]domain.DesiredStateTemplate, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list desired state templates")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT dst.id::text, dst.name, dst.platform, COALESCE(dst.instance_id::text, ''),
			COALESCE(i.name, ''), dst.resource_kind, dst.form_id, dst.desired_values,
			dst.severity, dst.enabled, dst.revision, dst.created_by, dst.updated_by,
			dst.created_at, dst.updated_at
		FROM desired_state_templates dst
		LEFT JOIN instances i ON i.id = dst.instance_id
		ORDER BY dst.name, dst.id`)
	if err != nil {
		return nil, postgresError("list desired state templates", err)
	}
	defer rows.Close()
	result := make([]domain.DesiredStateTemplate, 0)
	for rows.Next() {
		value, err := scanDesiredStateTemplate(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate desired state templates", err)
	}
	return result, nil
}

func (p *Postgres) GetDesiredStateTemplate(ctx context.Context, id string) (domain.DesiredStateTemplate, error) {
	if p == nil || p.pool == nil {
		return domain.DesiredStateTemplate{}, unavailable("get desired state template")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	value, err := scanDesiredStateTemplate(p.pool.QueryRow(ctx, `
		SELECT dst.id::text, dst.name, dst.platform, COALESCE(dst.instance_id::text, ''),
			COALESCE(i.name, ''), dst.resource_kind, dst.form_id, dst.desired_values,
			dst.severity, dst.enabled, dst.revision, dst.created_by, dst.updated_by,
			dst.created_at, dst.updated_at
		FROM desired_state_templates dst
		LEFT JOIN instances i ON i.id = dst.instance_id WHERE dst.id = $1`, valueID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DesiredStateTemplate{}, notFound("desired state template")
	}
	return value, err
}

func (p *Postgres) CreateDesiredStateTemplate(ctx context.Context, value domain.DesiredStateTemplate) (domain.DesiredStateTemplate, error) {
	if p == nil || p.pool == nil {
		return domain.DesiredStateTemplate{}, unavailable("create desired state template")
	}
	id, err := createUUID(value.ID)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	instanceID, err := nullableGovernanceUUID(value.InstanceID)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	valuesJSON, _ := json.Marshal(nonNilMap(value.DesiredValues))
	_, err = p.pool.Exec(ctx, `
		INSERT INTO desired_state_templates (
			id, name, platform, instance_id, resource_kind, form_id, desired_values,
			severity, enabled, revision, created_by, updated_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,1,$10,$11,$12,$13)`,
		id, value.Name, value.Platform, instanceID, value.ResourceKind, value.FormID, string(valuesJSON),
		value.Severity, value.Enabled, value.CreatedBy, value.UpdatedBy, value.CreatedAt, value.UpdatedAt)
	if err != nil {
		return domain.DesiredStateTemplate{}, postgresError("create desired state template", err)
	}
	return p.GetDesiredStateTemplate(ctx, value.ID)
}

func (p *Postgres) UpdateDesiredStateTemplate(ctx context.Context, value domain.DesiredStateTemplate) (domain.DesiredStateTemplate, error) {
	if p == nil || p.pool == nil {
		return domain.DesiredStateTemplate{}, unavailable("update desired state template")
	}
	id, err := lookupUUID(value.ID)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	instanceID, err := nullableGovernanceUUID(value.InstanceID)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	valuesJSON, _ := json.Marshal(nonNilMap(value.DesiredValues))
	tag, err := p.pool.Exec(ctx, `
		UPDATE desired_state_templates SET name=$2, platform=$3, instance_id=$4,
			resource_kind=$5, form_id=$6, desired_values=$7, severity=$8, enabled=$9,
			revision=revision+1, updated_by=$10, updated_at=$11
		WHERE id=$1 AND revision=$12`, id, value.Name, value.Platform, instanceID, value.ResourceKind,
		value.FormID, string(valuesJSON), value.Severity, value.Enabled, value.UpdatedBy, value.UpdatedAt, value.Revision)
	if err != nil {
		return domain.DesiredStateTemplate{}, postgresError("update desired state template", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.DesiredStateTemplate{}, p.governanceUpdateError(ctx, "desired_state_templates", id)
	}
	return p.GetDesiredStateTemplate(ctx, value.ID)
}

func (p *Postgres) DeleteDesiredStateTemplate(ctx context.Context, id string) error {
	if p == nil || p.pool == nil {
		return unavailable("delete desired state template")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("begin desired state template deletion", err)
	}
	defer rollback(tx)
	if _, err = tx.Exec(ctx, `
		UPDATE automation_suggestions SET status='expired', updated_at=now()
		WHERE source_type='config_drift' AND status IN ('suggested','dismissed')
		  AND source_id IN (SELECT id::text FROM config_drifts WHERE template_id=$1)`, valueID); err != nil {
		return postgresError("expire deleted template suggestions", err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM desired_state_templates WHERE id=$1`, valueID)
	if err != nil {
		return postgresError("delete desired state template", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("desired state template")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit desired state template deletion", err)
	}
	return nil
}

func (p *Postgres) ReconcileConfigDrifts(ctx context.Context, templateID string, at time.Time) ([]domain.ConfigDrift, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("reconcile config drifts")
	}
	templates, err := p.ListDesiredStateTemplates(ctx)
	if err != nil {
		return nil, err
	}
	snapshots, err := p.listLatestGovernanceSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	at = nonZeroTime(at)
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, postgresError("begin config drift reconciliation", err)
	}
	defer rollback(tx)
	evaluated := map[string]bool{}
	openKeys := map[string]bool{}
	for _, template := range templates {
		if templateID != "" && template.ID != templateID {
			continue
		}
		evaluated[template.ID] = true
		if !template.Enabled {
			continue
		}
		latest := map[string]domain.ConfigSnapshot{}
		for _, snapshot := range snapshots {
			if snapshot.Platform != template.Platform || snapshot.ResourceKind != template.ResourceKind || snapshot.FormID != template.FormID || template.InstanceID != "" && snapshot.InstanceID != template.InstanceID {
				continue
			}
			key := snapshot.ResourceID + "\x00" + snapshot.FormID
			if current, exists := latest[key]; !exists || snapshot.ObservedAt.After(current.ObservedAt) {
				latest[key] = snapshot
			}
		}
		for _, snapshot := range latest {
			for field, expected := range template.DesiredValues {
				actual, exists := snapshot.Values[field]
				if exists && governanceValueEqual(actual, expected) {
					continue
				}
				expectedJSON, _ := json.Marshal(expected)
				actualJSON, _ := json.Marshal(actual)
				var driftID string
				err := tx.QueryRow(ctx, `
					INSERT INTO config_drifts (
						id, template_id, snapshot_id, instance_id, resource_id, field_path,
						severity, status, expected_value, actual_value,
						first_detected_at, last_detected_at, resolved_at, updated_at
					) VALUES (gen_random_uuid(),$1,$2,$3,$4,$5,$6,'open',$7,$8,$9,$9,NULL,$9)
					ON CONFLICT (template_id, resource_id, field_path) DO UPDATE SET
						snapshot_id=EXCLUDED.snapshot_id, instance_id=EXCLUDED.instance_id,
						severity=EXCLUDED.severity, status='open', expected_value=EXCLUDED.expected_value,
						actual_value=EXCLUDED.actual_value, last_detected_at=EXCLUDED.last_detected_at,
						resolved_at=NULL, updated_at=EXCLUDED.updated_at
					RETURNING id::text`, mustLookupUUID(template.ID), mustLookupUUID(snapshot.ID),
					mustLookupUUID(snapshot.InstanceID), mustLookupUUID(snapshot.ResourceID), field,
					template.Severity, string(expectedJSON), string(actualJSON), at).Scan(&driftID)
				if err != nil {
					return nil, postgresError("upsert config drift", err)
				}
				openKeys[template.ID+"\x00"+snapshot.ResourceID+"\x00"+field] = true
				_, err = upsertAutomationSuggestionTx(ctx, tx, domain.AutomationSuggestion{
					SourceType: "config_drift", SourceID: driftID, InstanceID: snapshot.InstanceID,
					ResourceID: snapshot.ResourceID, ActionType: "resource_form", FormID: snapshot.FormID,
					Title: "修复配置漂移：" + snapshot.ResourceName, Reason: "字段 " + field + " 与期望状态不一致",
					ProposedValues: cloneMap(template.DesiredValues), Confidence: "exact",
					Status: domain.GovernanceSuggestionSuggested, CreatedAt: at, UpdatedAt: at,
				})
				if err != nil {
					return nil, err
				}
			}
		}
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, template_id::text, resource_id::text, field_path
		FROM config_drifts WHERE status='open' FOR UPDATE`)
	if err != nil {
		return nil, postgresError("lock open config drifts", err)
	}
	type openDrift struct{ id, templateID, resourceID, field string }
	open := make([]openDrift, 0)
	for rows.Next() {
		var value openDrift
		if err := rows.Scan(&value.id, &value.templateID, &value.resourceID, &value.field); err != nil {
			rows.Close()
			return nil, postgresError("scan open config drift", err)
		}
		open = append(open, value)
	}
	rows.Close()
	for _, value := range open {
		if !evaluated[value.templateID] || openKeys[value.templateID+"\x00"+value.resourceID+"\x00"+value.field] {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE config_drifts SET status='resolved', resolved_at=$2, updated_at=$2 WHERE id=$1`, mustLookupUUID(value.id), at); err != nil {
			return nil, postgresError("resolve config drift", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE automation_suggestions asg SET status='expired', updated_at=$1
		WHERE asg.source_type='config_drift'
		  AND EXISTS (
			SELECT 1 FROM config_drifts cd
			WHERE cd.id::text=asg.source_id AND cd.status='resolved'
		  )
		  AND (
			asg.status IN ('suggested','dismissed')
			OR (
				asg.status='submitted'
				AND EXISTS (
					SELECT 1 FROM governance_changes gc
					WHERE gc.id=asg.change_id
					  AND gc.status IN ('succeeded','failed','rolled_back','rollback_failed','rejected','canceled')
				)
			)
		  )`, at); err != nil {
		return nil, postgresError("expire resolved drift suggestions", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, postgresError("commit config drift reconciliation", err)
	}
	return p.ListConfigDrifts(ctx, domain.ConfigDriftFilter{TemplateID: templateID, Limit: 500})
}

func (p *Postgres) listLatestGovernanceSnapshots(ctx context.Context) ([]domain.ConfigSnapshot, error) {
	rows, err := p.pool.Query(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (resource_id, form_id) *
			FROM config_snapshots
			ORDER BY resource_id, form_id, observed_at DESC, id DESC
		)
		SELECT `+configSnapshotColumns+`
		FROM latest cs
		JOIN instances i ON i.id = cs.instance_id
		JOIN external_resources er ON er.id = cs.resource_id
		WHERE er.deleted_at IS NULL
		ORDER BY cs.observed_at DESC, cs.id DESC`)
	if err != nil {
		return nil, postgresError("list latest governance snapshots", err)
	}
	defer rows.Close()
	result := make([]domain.ConfigSnapshot, 0)
	for rows.Next() {
		value, err := scanConfigSnapshot(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate latest governance snapshots", err)
	}
	return result, nil
}

func (p *Postgres) ListConfigDrifts(ctx context.Context, filter domain.ConfigDriftFilter) ([]domain.ConfigDrift, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list config drifts")
	}
	instanceID, err := nullableGovernanceUUID(filter.InstanceID)
	if err != nil {
		return nil, err
	}
	templateID, err := nullableGovernanceUUID(filter.TemplateID)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT cd.id::text, cd.template_id::text, dst.name, cd.snapshot_id::text,
			cd.instance_id::text, i.name, i.kind, cd.resource_id::text, er.display_name,
			er.kind, dst.form_id, cd.field_path, cd.severity, cd.status,
			cd.expected_value, cd.actual_value, cd.first_detected_at, cd.last_detected_at,
			cd.resolved_at, cd.updated_at
		FROM config_drifts cd
		JOIN desired_state_templates dst ON dst.id=cd.template_id
		JOIN instances i ON i.id=cd.instance_id
		JOIN external_resources er ON er.id=cd.resource_id
		WHERE ($1::text='' OR cd.status=$1)
		  AND ($2::text='' OR cd.severity=$2)
		  AND ($3::uuid IS NULL OR cd.instance_id=$3)
		  AND ($4::uuid IS NULL OR cd.template_id=$4)
		ORDER BY CASE cd.severity WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END,
			cd.last_detected_at DESC
		LIMIT $5`, strings.TrimSpace(filter.Status), strings.TrimSpace(filter.Severity),
		instanceID, templateID, normalizedGovernanceLimit(filter.Limit))
	if err != nil {
		return nil, postgresError("list config drifts", err)
	}
	defer rows.Close()
	result := make([]domain.ConfigDrift, 0)
	for rows.Next() {
		var value domain.ConfigDrift
		var platform string
		var expectedJSON, actualJSON []byte
		var resolvedAt pgtype.Timestamptz
		if err := rows.Scan(&value.ID, &value.TemplateID, &value.TemplateName, &value.SnapshotID,
			&value.InstanceID, &value.InstanceName, &platform, &value.ResourceID, &value.ResourceName,
			&value.ResourceKind, &value.FormID, &value.FieldPath, &value.Severity, &value.Status,
			&expectedJSON, &actualJSON, &value.FirstDetectedAt, &value.LastDetectedAt,
			&resolvedAt, &value.UpdatedAt); err != nil {
			return nil, postgresError("scan config drift", err)
		}
		value.Platform = domain.PlatformKind(platform)
		if err := json.Unmarshal(expectedJSON, &value.ExpectedValue); err != nil {
			return nil, unavailable("decode expected config value")
		}
		if err := json.Unmarshal(actualJSON, &value.ActualValue); err != nil {
			return nil, unavailable("decode actual config value")
		}
		if resolvedAt.Valid {
			resolved := resolvedAt.Time
			value.ResolvedAt = &resolved
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate config drifts", err)
	}
	return result, nil
}

func (p *Postgres) GetGovernanceSummary(ctx context.Context, since time.Time) (domain.GovernanceSummary, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceSummary{}, unavailable("get governance summary")
	}
	var value domain.GovernanceSummary
	err := p.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM config_snapshots WHERE observed_at >= $1),
			(SELECT count(*) FROM config_drifts WHERE status='open'),
			(SELECT count(*) FROM config_drifts WHERE status='open' AND severity='critical'),
			(SELECT count(*) FROM automation_suggestions WHERE status='suggested'),
			(SELECT count(*) FROM governance_changes WHERE status='pending_approval'),
			(SELECT count(*) FROM governance_changes WHERE status IN ('approved','scheduled')),
			(SELECT count(*) FROM governance_changes WHERE status IN ('failed','rollback_failed'))`, since).Scan(
		&value.Snapshots24H, &value.OpenDrifts, &value.CriticalDrifts, &value.Suggestions,
		&value.PendingApprovals, &value.ScheduledChanges, &value.FailedChanges,
	)
	if err != nil {
		return domain.GovernanceSummary{}, postgresError("get governance summary", err)
	}
	return value, nil
}

func getLatestConfigSnapshot(ctx context.Context, tx pgx.Tx, resourceID, formID string) (domain.ConfigSnapshot, error) {
	value, err := scanConfigSnapshot(tx.QueryRow(ctx, `
		SELECT `+configSnapshotColumns+`
		FROM config_snapshots cs
		JOIN instances i ON i.id=cs.instance_id
		JOIN external_resources er ON er.id=cs.resource_id
		WHERE cs.resource_id=$1 AND cs.form_id=$2
		ORDER BY cs.observed_at DESC, cs.id DESC LIMIT 1`, mustLookupUUID(resourceID), formID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ConfigSnapshot{}, notFound("config snapshot")
	}
	return value, err
}

func scanConfigSnapshot(row rowScanner) (domain.ConfigSnapshot, error) {
	var value domain.ConfigSnapshot
	var platform string
	var valuesJSON []byte
	if err := row.Scan(&value.ID, &value.InstanceID, &value.InstanceName, &platform,
		&value.ResourceID, &value.ResourceName, &value.ResourceKind, &value.FormID,
		&value.Source, &valuesJSON, &value.Checksum, &value.FieldCoverage, &value.MissingFields,
		&value.ObservedAt, &value.CreatedAt); err != nil {
		return domain.ConfigSnapshot{}, err
	}
	value.Platform = domain.PlatformKind(platform)
	if err := json.Unmarshal(valuesJSON, &value.Values); err != nil {
		return domain.ConfigSnapshot{}, unavailable("decode config snapshot")
	}
	return value, nil
}

func scanDesiredStateTemplate(row rowScanner) (domain.DesiredStateTemplate, error) {
	var value domain.DesiredStateTemplate
	var platform string
	var valuesJSON []byte
	if err := row.Scan(&value.ID, &value.Name, &platform, &value.InstanceID, &value.InstanceName,
		&value.ResourceKind, &value.FormID, &valuesJSON, &value.Severity, &value.Enabled,
		&value.Revision, &value.CreatedBy, &value.UpdatedBy, &value.CreatedAt, &value.UpdatedAt); err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	value.Platform = domain.PlatformKind(platform)
	if err := json.Unmarshal(valuesJSON, &value.DesiredValues); err != nil {
		return domain.DesiredStateTemplate{}, unavailable("decode desired state template")
	}
	return value, nil
}

func nullableGovernanceUUID(value string) (any, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	return lookupUUID(value)
}

func mustLookupUUID(value string) pgtype.UUID {
	id, _ := lookupUUID(value)
	return id
}

func normalizedGovernanceLimit(value int) int {
	if value <= 0 {
		return 100
	}
	if value > 500 {
		return 500
	}
	return value
}

func (p *Postgres) governanceUpdateError(ctx context.Context, table string, id pgtype.UUID) error {
	allowed := map[string]bool{"desired_state_templates": true, "maintenance_windows": true, "runbook_bindings": true}
	if !allowed[table] {
		return conflict("governance update")
	}
	var exists bool
	query := fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE id=$1)", table)
	if err := p.pool.QueryRow(ctx, query, id).Scan(&exists); err != nil {
		return postgresError("check governance record", err)
	}
	if !exists {
		return notFound("governance record")
	}
	return conflict("governance revision")
}

func (p *Postgres) ListMaintenanceWindows(ctx context.Context) ([]domain.MaintenanceWindow, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list maintenance windows")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT mw.id::text, mw.name, COALESCE(mw.instance_id::text,''), COALESCE(i.name,''),
			mw.timezone, mw.weekdays, mw.start_minute, mw.duration_minutes, mw.enabled,
			mw.revision, mw.created_by, mw.updated_by, mw.created_at, mw.updated_at
		FROM maintenance_windows mw LEFT JOIN instances i ON i.id=mw.instance_id
		ORDER BY mw.name, mw.id`)
	if err != nil {
		return nil, postgresError("list maintenance windows", err)
	}
	defer rows.Close()
	result := make([]domain.MaintenanceWindow, 0)
	for rows.Next() {
		value, err := scanMaintenanceWindow(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate maintenance windows", err)
	}
	return result, nil
}

func (p *Postgres) GetMaintenanceWindow(ctx context.Context, id string) (domain.MaintenanceWindow, error) {
	if p == nil || p.pool == nil {
		return domain.MaintenanceWindow{}, unavailable("get maintenance window")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	value, err := scanMaintenanceWindow(p.pool.QueryRow(ctx, `
		SELECT mw.id::text, mw.name, COALESCE(mw.instance_id::text,''), COALESCE(i.name,''),
			mw.timezone, mw.weekdays, mw.start_minute, mw.duration_minutes, mw.enabled,
			mw.revision, mw.created_by, mw.updated_by, mw.created_at, mw.updated_at
		FROM maintenance_windows mw LEFT JOIN instances i ON i.id=mw.instance_id WHERE mw.id=$1`, valueID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MaintenanceWindow{}, notFound("maintenance window")
	}
	return value, err
}

func (p *Postgres) CreateMaintenanceWindow(ctx context.Context, value domain.MaintenanceWindow) (domain.MaintenanceWindow, error) {
	if p == nil || p.pool == nil {
		return domain.MaintenanceWindow{}, unavailable("create maintenance window")
	}
	id, err := createUUID(value.ID)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	instanceID, err := nullableGovernanceUUID(value.InstanceID)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO maintenance_windows (
			id,name,instance_id,timezone,weekdays,start_minute,duration_minutes,
			enabled,revision,created_by,updated_by,created_at,updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1,$9,$10,$11,$12)`,
		id, value.Name, instanceID, value.Timezone, value.Weekdays, value.StartMinute,
		value.DurationMinutes, value.Enabled, value.CreatedBy, value.UpdatedBy, value.CreatedAt, value.UpdatedAt)
	if err != nil {
		return domain.MaintenanceWindow{}, postgresError("create maintenance window", err)
	}
	return p.GetMaintenanceWindow(ctx, value.ID)
}

func (p *Postgres) UpdateMaintenanceWindow(ctx context.Context, value domain.MaintenanceWindow) (domain.MaintenanceWindow, error) {
	if p == nil || p.pool == nil {
		return domain.MaintenanceWindow{}, unavailable("update maintenance window")
	}
	id, err := lookupUUID(value.ID)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	instanceID, err := nullableGovernanceUUID(value.InstanceID)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE maintenance_windows SET name=$2,instance_id=$3,timezone=$4,weekdays=$5,
			start_minute=$6,duration_minutes=$7,enabled=$8,revision=revision+1,
			updated_by=$9,updated_at=$10 WHERE id=$1 AND revision=$11`,
		id, value.Name, instanceID, value.Timezone, value.Weekdays, value.StartMinute,
		value.DurationMinutes, value.Enabled, value.UpdatedBy, value.UpdatedAt, value.Revision)
	if err != nil {
		return domain.MaintenanceWindow{}, postgresError("update maintenance window", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.MaintenanceWindow{}, p.governanceUpdateError(ctx, "maintenance_windows", id)
	}
	return p.GetMaintenanceWindow(ctx, value.ID)
}

func (p *Postgres) DeleteMaintenanceWindow(ctx context.Context, id string) error {
	if p == nil || p.pool == nil {
		return unavailable("delete maintenance window")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM maintenance_windows WHERE id=$1`, valueID)
	if err != nil {
		return postgresError("delete maintenance window", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("maintenance window")
	}
	return nil
}

func scanMaintenanceWindow(row rowScanner) (domain.MaintenanceWindow, error) {
	var value domain.MaintenanceWindow
	var weekdays []int16
	var startMinute, durationMinutes int16
	if err := row.Scan(&value.ID, &value.Name, &value.InstanceID, &value.InstanceName,
		&value.Timezone, &weekdays, &startMinute, &durationMinutes, &value.Enabled,
		&value.Revision, &value.CreatedBy, &value.UpdatedBy, &value.CreatedAt, &value.UpdatedAt); err != nil {
		return domain.MaintenanceWindow{}, err
	}
	value.StartMinute, value.DurationMinutes = int(startMinute), int(durationMinutes)
	value.Weekdays = make([]int, len(weekdays))
	for index, weekday := range weekdays {
		value.Weekdays[index] = int(weekday)
	}
	return value, nil
}

func (p *Postgres) ListRunbookBindings(ctx context.Context) ([]domain.RunbookBinding, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list runbook bindings")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text,name,alert_rule_type,platform,resource_kind,action_id,steps,
			notify_on_failure,enabled,revision,created_by,updated_by,created_at,updated_at
		FROM runbook_bindings ORDER BY name,id`)
	if err != nil {
		return nil, postgresError("list runbook bindings", err)
	}
	defer rows.Close()
	result := make([]domain.RunbookBinding, 0)
	for rows.Next() {
		value, err := scanRunbookBinding(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate runbook bindings", err)
	}
	return result, nil
}

func (p *Postgres) CreateRunbookBinding(ctx context.Context, value domain.RunbookBinding) (domain.RunbookBinding, error) {
	if p == nil || p.pool == nil {
		return domain.RunbookBinding{}, unavailable("create runbook binding")
	}
	id, err := createUUID(value.ID)
	if err != nil {
		return domain.RunbookBinding{}, err
	}
	stepsJSON, _ := json.Marshal(value.Steps)
	_, err = p.pool.Exec(ctx, `
		INSERT INTO runbook_bindings (
			id,name,alert_rule_type,platform,resource_kind,action_id,steps,
			notify_on_failure,enabled,revision,created_by,updated_by,created_at,updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,1,$10,$11,$12,$13)`,
		id, value.Name, value.AlertRuleType, value.Platform, value.ResourceKind, value.ActionID,
		string(stepsJSON), value.NotifyOnFailure, value.Enabled, value.CreatedBy, value.UpdatedBy,
		value.CreatedAt, value.UpdatedAt)
	if err != nil {
		return domain.RunbookBinding{}, postgresError("create runbook binding", err)
	}
	return p.getRunbookBinding(ctx, value.ID)
}

func (p *Postgres) UpdateRunbookBinding(ctx context.Context, value domain.RunbookBinding) (domain.RunbookBinding, error) {
	if p == nil || p.pool == nil {
		return domain.RunbookBinding{}, unavailable("update runbook binding")
	}
	id, err := lookupUUID(value.ID)
	if err != nil {
		return domain.RunbookBinding{}, err
	}
	stepsJSON, _ := json.Marshal(value.Steps)
	tag, err := p.pool.Exec(ctx, `
		UPDATE runbook_bindings SET name=$2,alert_rule_type=$3,platform=$4,resource_kind=$5,
			action_id=$6,steps=$7,notify_on_failure=$8,enabled=$9,revision=revision+1,
			updated_by=$10,updated_at=$11 WHERE id=$1 AND revision=$12`,
		id, value.Name, value.AlertRuleType, value.Platform, value.ResourceKind, value.ActionID,
		string(stepsJSON), value.NotifyOnFailure, value.Enabled, value.UpdatedBy, value.UpdatedAt, value.Revision)
	if err != nil {
		return domain.RunbookBinding{}, postgresError("update runbook binding", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.RunbookBinding{}, p.governanceUpdateError(ctx, "runbook_bindings", id)
	}
	return p.getRunbookBinding(ctx, value.ID)
}

func (p *Postgres) DeleteRunbookBinding(ctx context.Context, id string) error {
	if p == nil || p.pool == nil {
		return unavailable("delete runbook binding")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM runbook_bindings WHERE id=$1`, valueID)
	if err != nil {
		return postgresError("delete runbook binding", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("runbook binding")
	}
	return nil
}

func (p *Postgres) getRunbookBinding(ctx context.Context, id string) (domain.RunbookBinding, error) {
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.RunbookBinding{}, err
	}
	value, err := scanRunbookBinding(p.pool.QueryRow(ctx, `
		SELECT id::text,name,alert_rule_type,platform,resource_kind,action_id,steps,
			notify_on_failure,enabled,revision,created_by,updated_by,created_at,updated_at
		FROM runbook_bindings WHERE id=$1`, valueID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.RunbookBinding{}, notFound("runbook binding")
	}
	return value, err
}

func scanRunbookBinding(row rowScanner) (domain.RunbookBinding, error) {
	var value domain.RunbookBinding
	var platform string
	var stepsJSON []byte
	if err := row.Scan(&value.ID, &value.Name, &value.AlertRuleType, &platform,
		&value.ResourceKind, &value.ActionID, &stepsJSON, &value.NotifyOnFailure, &value.Enabled,
		&value.Revision, &value.CreatedBy, &value.UpdatedBy, &value.CreatedAt, &value.UpdatedAt); err != nil {
		return domain.RunbookBinding{}, err
	}
	value.Platform = domain.PlatformKind(platform)
	if err := json.Unmarshal(stepsJSON, &value.Steps); err != nil {
		return domain.RunbookBinding{}, unavailable("decode runbook steps")
	}
	return value, nil
}

const automationSuggestionColumns = `
	asg.id::text, asg.source_type, asg.source_id, COALESCE(asg.incident_id::text,''),
	asg.instance_id::text, i.name, i.kind, asg.resource_id::text, er.display_name,
	er.kind, asg.action_type, COALESCE(asg.form_id,''), COALESCE(asg.action_id,''),
	asg.title, asg.reason, asg.proposed_values, asg.confidence, asg.status,
	COALESCE(asg.change_id::text,''), asg.created_at, asg.updated_at`

func (p *Postgres) UpsertAutomationSuggestion(ctx context.Context, value domain.AutomationSuggestion) (domain.AutomationSuggestion, error) {
	if p == nil || p.pool == nil {
		return domain.AutomationSuggestion{}, unavailable("upsert automation suggestion")
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.AutomationSuggestion{}, postgresError("begin automation suggestion", err)
	}
	defer rollback(tx)
	result, err := upsertAutomationSuggestionTx(ctx, tx, value)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.AutomationSuggestion{}, postgresError("commit automation suggestion", err)
	}
	return result, nil
}

func upsertAutomationSuggestionTx(ctx context.Context, tx pgx.Tx, value domain.AutomationSuggestion) (domain.AutomationSuggestion, error) {
	instanceID, err := lookupUUID(value.InstanceID)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	resourceID, err := lookupUUID(value.ResourceID)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	incidentID, err := nullableGovernanceUUID(value.IncidentID)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	valuesJSON, _ := json.Marshal(nonNilMap(value.ProposedValues))
	var existingID string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM automation_suggestions
		WHERE source_type=$1 AND source_id=$2 AND resource_id=$3 AND action_type=$4
		  AND form_id IS NOT DISTINCT FROM NULLIF($5,'')
		  AND action_id IS NOT DISTINCT FROM NULLIF($6,'')
		FOR UPDATE`, value.SourceType, value.SourceID, resourceID, value.ActionType, value.FormID, value.ActionID).Scan(&existingID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.AutomationSuggestion{}, postgresError("find automation suggestion", err)
	}
	if existingID == "" {
		var id any = nil
		if strings.TrimSpace(value.ID) != "" {
			createdID, err := createUUID(value.ID)
			if err != nil {
				return domain.AutomationSuggestion{}, err
			}
			id = createdID
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO automation_suggestions (
				id,source_type,source_id,incident_id,instance_id,resource_id,action_type,
				form_id,action_id,title,reason,proposed_values,confidence,status,created_at,updated_at
			) VALUES (COALESCE($1::uuid,gen_random_uuid()),$2,$3,$4,$5,$6,$7,NULLIF($8,''),NULLIF($9,''),$10,$11,$12,$13,$14,$15,$16)
			RETURNING id::text`, id, value.SourceType, value.SourceID, incidentID, instanceID,
			resourceID, value.ActionType, value.FormID, value.ActionID, value.Title, value.Reason,
			string(valuesJSON), value.Confidence, value.Status, value.CreatedAt, value.UpdatedAt).Scan(&existingID)
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE automation_suggestions SET incident_id=$2,instance_id=$3,title=$4,reason=$5,
				proposed_values=$6,confidence=$7,updated_at=$8,
				status=CASE
					WHEN status='expired' AND $9='suggested' THEN 'suggested'
					WHEN status='submitted' AND $9='suggested' AND EXISTS (
						SELECT 1 FROM governance_changes gc WHERE gc.id=change_id
						  AND gc.status IN ('failed','rolled_back','rollback_failed')
					) THEN 'suggested'
					ELSE status
				END,
				change_id=CASE
					WHEN status='expired' AND $9='suggested' THEN NULL
					WHEN status='submitted' AND $9='suggested' AND EXISTS (
						SELECT 1 FROM governance_changes gc WHERE gc.id=change_id
						  AND gc.status IN ('failed','rolled_back','rollback_failed')
					) THEN NULL
					ELSE change_id
				END
			WHERE id=$1`,
			mustLookupUUID(existingID), incidentID, instanceID, value.Title, value.Reason,
			string(valuesJSON), value.Confidence, value.UpdatedAt, value.Status)
	}
	if err != nil {
		return domain.AutomationSuggestion{}, postgresError("upsert automation suggestion", err)
	}
	return getAutomationSuggestionTx(ctx, tx, existingID)
}

func (p *Postgres) ListAutomationSuggestions(ctx context.Context, filter domain.AutomationSuggestionFilter) ([]domain.AutomationSuggestion, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list automation suggestions")
	}
	instanceID, err := nullableGovernanceUUID(filter.InstanceID)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+automationSuggestionColumns+`
		FROM automation_suggestions asg
		JOIN instances i ON i.id=asg.instance_id
		JOIN external_resources er ON er.id=asg.resource_id
		WHERE ($1::text='' OR asg.status=$1)
		  AND ($2::text='' OR asg.source_type=$2)
		  AND ($3::uuid IS NULL OR asg.instance_id=$3)
		ORDER BY asg.updated_at DESC,asg.id
		LIMIT $4`, strings.TrimSpace(filter.Status), strings.TrimSpace(filter.SourceType),
		instanceID, normalizedGovernanceLimit(filter.Limit))
	if err != nil {
		return nil, postgresError("list automation suggestions", err)
	}
	defer rows.Close()
	result := make([]domain.AutomationSuggestion, 0)
	for rows.Next() {
		value, err := scanAutomationSuggestion(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate automation suggestions", err)
	}
	return result, nil
}

func (p *Postgres) GetAutomationSuggestion(ctx context.Context, id string) (domain.AutomationSuggestion, error) {
	if p == nil || p.pool == nil {
		return domain.AutomationSuggestion{}, unavailable("get automation suggestion")
	}
	return getAutomationSuggestionWithQuerier(ctx, p.pool, id)
}

func getAutomationSuggestionTx(ctx context.Context, tx pgx.Tx, id string) (domain.AutomationSuggestion, error) {
	return getAutomationSuggestionWithQuerier(ctx, tx, id)
}

func getAutomationSuggestionWithQuerier(ctx context.Context, querier postgresQuerier, id string) (domain.AutomationSuggestion, error) {
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	value, err := scanAutomationSuggestion(querier.QueryRow(ctx, `
		SELECT `+automationSuggestionColumns+`
		FROM automation_suggestions asg
		JOIN instances i ON i.id=asg.instance_id
		JOIN external_resources er ON er.id=asg.resource_id
		WHERE asg.id=$1`, valueID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AutomationSuggestion{}, notFound("automation suggestion")
	}
	return value, err
}

func (p *Postgres) UpdateAutomationSuggestionStatus(ctx context.Context, id, status, changeID string, at time.Time) (domain.AutomationSuggestion, error) {
	if p == nil || p.pool == nil {
		return domain.AutomationSuggestion{}, unavailable("update automation suggestion")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	changeUUID, err := nullableGovernanceUUID(changeID)
	if err != nil {
		return domain.AutomationSuggestion{}, err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE automation_suggestions SET status=$2,change_id=$3,updated_at=$4
		WHERE id=$1 AND status='suggested' AND $2 IN ('submitted','dismissed')`,
		valueID, status, changeUUID, at)
	if err != nil {
		return domain.AutomationSuggestion{}, postgresError("update automation suggestion", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.AutomationSuggestion{}, conflict("automation suggestion status")
	}
	return p.GetAutomationSuggestion(ctx, id)
}

func (p *Postgres) ExpireAutomationSuggestions(ctx context.Context, sourceType, sourceID string, at time.Time) error {
	if p == nil || p.pool == nil {
		return unavailable("expire automation suggestions")
	}
	_, err := p.pool.Exec(ctx, `UPDATE automation_suggestions SET status='expired',updated_at=$3 WHERE source_type=$1 AND source_id=$2 AND status='suggested'`, sourceType, sourceID, at)
	if err != nil {
		return postgresError("expire automation suggestions", err)
	}
	return nil
}

func scanAutomationSuggestion(row rowScanner) (domain.AutomationSuggestion, error) {
	var value domain.AutomationSuggestion
	var platform string
	var valuesJSON []byte
	if err := row.Scan(&value.ID, &value.SourceType, &value.SourceID, &value.IncidentID,
		&value.InstanceID, &value.InstanceName, &platform, &value.ResourceID, &value.ResourceName,
		&value.ResourceKind, &value.ActionType, &value.FormID, &value.ActionID, &value.Title,
		&value.Reason, &valuesJSON, &value.Confidence, &value.Status, &value.ChangeID,
		&value.CreatedAt, &value.UpdatedAt); err != nil {
		return domain.AutomationSuggestion{}, err
	}
	value.Platform = domain.PlatformKind(platform)
	if err := json.Unmarshal(valuesJSON, &value.ProposedValues); err != nil {
		return domain.AutomationSuggestion{}, unavailable("decode automation suggestion")
	}
	return value, nil
}

const governanceChangeColumns = `
	gc.id::text, COALESCE(gc.suggestion_id::text,''), COALESCE(gc.incident_id::text,''),
	gc.instance_id::text, i.name, i.kind, gc.resource_id::text, er.display_name, er.kind,
	gc.action_type, COALESCE(gc.form_id,''), COALESCE(gc.action_id,''), gc.action_label,
	COALESCE(gc.expected_revision,''), gc.values, gc.before_values, gc.after_values,
	gc.rollback_values, gc.status, gc.scheduled_for, COALESCE(gc.maintenance_window_id::text,''),
	gc.auto_rollback, gc.requested_by, COALESCE(gc.approved_by,''), COALESCE(gc.rejected_by,''),
	gc.revision, COALESCE(gc.error_code,''), COALESCE(gc.error_message,''), gc.result,
	gc.requested_at, gc.decided_at, gc.started_at, gc.finished_at, gc.updated_at,
	COALESCE(gc.lease_owner,''), gc.lease_until`

func (p *Postgres) CreateGovernanceChange(ctx context.Context, value domain.GovernanceChange) (domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceChange{}, unavailable("create governance change")
	}
	id, err := createUUID(value.ID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	instanceID, err := lookupUUID(value.InstanceID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	resourceID, err := lookupUUID(value.ResourceID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	suggestionID, err := nullableGovernanceUUID(value.SuggestionID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	incidentID, err := nullableGovernanceUUID(value.IncidentID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	windowID, err := nullableGovernanceUUID(value.MaintenanceWindowID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	valuesJSON, _ := json.Marshal(nonNilMap(value.Values))
	beforeJSON, _ := json.Marshal(nonNilMap(value.BeforeValues))
	afterJSON, _ := json.Marshal(nonNilMap(value.AfterValues))
	rollbackJSON, _ := json.Marshal(nonNilMap(value.RollbackValues))
	resultJSON, _ := json.Marshal(nonNilMap(value.Result))
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.GovernanceChange{}, postgresError("begin governance change", err)
	}
	defer rollback(tx)
	_, err = tx.Exec(ctx, `
		INSERT INTO governance_changes (
			id,suggestion_id,incident_id,instance_id,resource_id,action_type,form_id,action_id,
			action_label,expected_revision,values,before_values,after_values,rollback_values,
			status,scheduled_for,maintenance_window_id,auto_rollback,requested_by,revision,
			result,requested_at,updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,''),NULLIF($8,''),$9,NULLIF($10,''),$11,$12,$13,$14,
			'pending_approval',$15,$16,$17,$18,1,$19,$20,$20)`,
		id, suggestionID, incidentID, instanceID, resourceID, value.ActionType, value.FormID,
		value.ActionID, value.ActionLabel, value.ExpectedRevision, string(valuesJSON), string(beforeJSON),
		string(afterJSON), string(rollbackJSON), value.ScheduledFor, windowID, value.AutoRollback,
		value.RequestedBy, string(resultJSON), value.RequestedAt)
	if err != nil {
		return domain.GovernanceChange{}, postgresError("create governance change", err)
	}
	if err := insertGovernanceEvent(ctx, tx, id, "requested", value.RequestedBy, "自动化建议已提交审批", nil, value.RequestedAt); err != nil {
		return domain.GovernanceChange{}, err
	}
	if suggestionID != nil {
		tag, err := tx.Exec(ctx, `UPDATE automation_suggestions SET status='submitted',change_id=$2,updated_at=$3 WHERE id=$1 AND status='suggested'`, suggestionID, id, value.RequestedAt)
		if err != nil {
			return domain.GovernanceChange{}, postgresError("submit automation suggestion", err)
		}
		if tag.RowsAffected() == 0 {
			return domain.GovernanceChange{}, conflict("automation suggestion submission")
		}
	}
	created, err := getGovernanceChangeTx(ctx, tx, value.ID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.GovernanceChange{}, postgresError("commit governance change", err)
	}
	return created, nil
}

func (p *Postgres) ListGovernanceChanges(ctx context.Context, filter domain.GovernanceChangeFilter) ([]domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list governance changes")
	}
	instanceID, err := nullableGovernanceUUID(filter.InstanceID)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+governanceChangeColumns+`
		FROM governance_changes gc
		JOIN instances i ON i.id=gc.instance_id
		JOIN external_resources er ON er.id=gc.resource_id
		WHERE ($1::text='' OR gc.status=$1) AND ($2::uuid IS NULL OR gc.instance_id=$2)
		ORDER BY gc.requested_at DESC,gc.id LIMIT $3`,
		strings.TrimSpace(filter.Status), instanceID, normalizedGovernanceLimit(filter.Limit))
	if err != nil {
		return nil, postgresError("list governance changes", err)
	}
	defer rows.Close()
	result := make([]domain.GovernanceChange, 0)
	for rows.Next() {
		value, err := scanGovernanceChange(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate governance changes", err)
	}
	for index := range result {
		result[index].Timeline, err = p.listGovernanceEvents(ctx, result[index].ID)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (p *Postgres) GetGovernanceChange(ctx context.Context, id string) (domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceChange{}, unavailable("get governance change")
	}
	value, err := getGovernanceChangeWithQuerier(ctx, p.pool, id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	value.Timeline, err = p.listGovernanceEvents(ctx, id)
	return value, err
}

func getGovernanceChangeTx(ctx context.Context, tx pgx.Tx, id string) (domain.GovernanceChange, error) {
	value, err := getGovernanceChangeWithQuerier(ctx, tx, id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	rows, err := tx.Query(ctx, `SELECT id,change_id::text,event_type,actor,message,details,occurred_at FROM governance_change_events WHERE change_id=$1 ORDER BY occurred_at,id`, mustLookupUUID(id))
	if err != nil {
		return domain.GovernanceChange{}, postgresError("list governance change events", err)
	}
	value.Timeline, err = scanGovernanceEvents(rows)
	rows.Close()
	return value, err
}

func getGovernanceChangeWithQuerier(ctx context.Context, querier postgresQuerier, id string) (domain.GovernanceChange, error) {
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	value, err := scanGovernanceChange(querier.QueryRow(ctx, `
		SELECT `+governanceChangeColumns+`
		FROM governance_changes gc
		JOIN instances i ON i.id=gc.instance_id
		JOIN external_resources er ON er.id=gc.resource_id WHERE gc.id=$1`, valueID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.GovernanceChange{}, notFound("governance change")
	}
	return value, err
}

func (p *Postgres) DecideGovernanceChange(ctx context.Context, id, decision, actor string, scheduledFor *time.Time, at time.Time) (domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceChange{}, unavailable("decide governance change")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.GovernanceChange{}, postgresError("begin governance decision", err)
	}
	defer rollback(tx)
	var status string
	var currentSchedule pgtype.Timestamptz
	if err := tx.QueryRow(ctx, `SELECT status,scheduled_for FROM governance_changes WHERE id=$1 FOR UPDATE`, valueID).Scan(&status, &currentSchedule); errors.Is(err, pgx.ErrNoRows) {
		return domain.GovernanceChange{}, notFound("governance change")
	} else if err != nil {
		return domain.GovernanceChange{}, postgresError("lock governance change", err)
	}
	if status != domain.GovernanceChangePendingApproval {
		return domain.GovernanceChange{}, conflict("governance change decision")
	}
	message := "治理变更已拒绝"
	eventType := "rejected"
	if decision == domain.GovernanceChangeRejected {
		_, err = tx.Exec(ctx, `UPDATE governance_changes SET status='rejected',rejected_by=$2,decided_at=$3,updated_at=$3,revision=revision+1 WHERE id=$1`, valueID, actor, at)
	} else if decision == domain.GovernanceChangeApproved {
		effective := scheduledFor
		if effective == nil && currentSchedule.Valid {
			copy := currentSchedule.Time
			effective = &copy
		}
		newStatus := domain.GovernanceChangeApproved
		if effective != nil && effective.After(at) {
			newStatus = domain.GovernanceChangeScheduled
		}
		_, err = tx.Exec(ctx, `UPDATE governance_changes SET status=$2,approved_by=$3,decided_at=$4,scheduled_for=$5,updated_at=$4,revision=revision+1 WHERE id=$1`, valueID, newStatus, actor, at, effective)
		message, eventType = "治理变更已批准，等待执行窗口", "approved"
	} else {
		return domain.GovernanceChange{}, conflict("governance change decision")
	}
	if err != nil {
		return domain.GovernanceChange{}, postgresError("decide governance change", err)
	}
	if err := insertGovernanceEvent(ctx, tx, valueID, eventType, actor, message, map[string]any{"scheduledFor": scheduledFor}, at); err != nil {
		return domain.GovernanceChange{}, err
	}
	value, err := getGovernanceChangeTx(ctx, tx, id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.GovernanceChange{}, postgresError("commit governance decision", err)
	}
	return value, nil
}

func (p *Postgres) ClaimGovernanceChange(ctx context.Context, worker string, lease time.Duration, at time.Time) (domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceChange{}, unavailable("claim governance change")
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.GovernanceChange{}, postgresError("begin governance claim", err)
	}
	defer rollback(tx)
	var id, mode string
	err = tx.QueryRow(ctx, `
		SELECT id::text,status FROM governance_changes
		WHERE status IN ('approved','scheduled','executing','rollback_pending')
		  AND COALESCE(scheduled_for,requested_at) <= $1
		  AND (lease_until IS NULL OR lease_until <= $1)
		ORDER BY COALESCE(scheduled_for,requested_at),requested_at,id
		LIMIT 1 FOR UPDATE SKIP LOCKED`, at).Scan(&id, &mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.GovernanceChange{}, notFound("governance change")
	}
	if err != nil {
		return domain.GovernanceChange{}, postgresError("claim governance change", err)
	}
	newStatus := domain.GovernanceChangeExecuting
	if mode == domain.GovernanceChangeRollbackPending {
		newStatus = mode
	}
	until := at.Add(lease)
	_, err = tx.Exec(ctx, `
		UPDATE governance_changes SET status=$2,lease_owner=$3,lease_until=$4,
			started_at=COALESCE(started_at,$5),updated_at=$5,revision=revision+1 WHERE id=$1`,
		mustLookupUUID(id), newStatus, worker, until, at)
	if err != nil {
		return domain.GovernanceChange{}, postgresError("lease governance change", err)
	}
	if err := insertGovernanceEvent(ctx, tx, mustLookupUUID(id), "executing", "system", "治理 worker 已领取任务", map[string]any{"mode": mode}, at); err != nil {
		return domain.GovernanceChange{}, err
	}
	value, err := getGovernanceChangeTx(ctx, tx, id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.GovernanceChange{}, postgresError("commit governance claim", err)
	}
	value.Status = mode
	value.ClaimMode = mode
	if mode != domain.GovernanceChangeRollbackPending {
		value.Status = domain.GovernanceChangeExecuting
	}
	return value, nil
}

func (p *Postgres) DeferGovernanceChange(ctx context.Context, id, worker string, next time.Time, reason string, at time.Time) (domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceChange{}, unavailable("defer governance change")
	}
	valueID, err := lookupUUID(id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.GovernanceChange{}, postgresError("begin governance deferral", err)
	}
	defer rollback(tx)
	tag, err := tx.Exec(ctx, `
		UPDATE governance_changes SET status='scheduled',scheduled_for=$3,lease_owner=NULL,
			lease_until=NULL,updated_at=$4,revision=revision+1 WHERE id=$1 AND lease_owner=$2`,
		valueID, worker, next, at)
	if err != nil {
		return domain.GovernanceChange{}, postgresError("defer governance change", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.GovernanceChange{}, leaseLost("governance change")
	}
	if err := insertGovernanceEvent(ctx, tx, valueID, "deferred", "system", reason, map[string]any{"scheduledFor": next}, at); err != nil {
		return domain.GovernanceChange{}, err
	}
	value, err := getGovernanceChangeTx(ctx, tx, id)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.GovernanceChange{}, postgresError("commit governance deferral", err)
	}
	return value, nil
}

func (p *Postgres) CompleteGovernanceChange(ctx context.Context, completion domain.GovernanceChangeCompletion) (domain.GovernanceChange, error) {
	if p == nil || p.pool == nil {
		return domain.GovernanceChange{}, unavailable("complete governance change")
	}
	id, err := lookupUUID(completion.ID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	resultJSON, _ := json.Marshal(nonNilMap(completion.Result))
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.GovernanceChange{}, postgresError("begin governance completion", err)
	}
	defer rollback(tx)
	finished := any(completion.FinishedAt)
	if completion.Status == domain.GovernanceChangeRollbackPending {
		finished = nil
	}
	tag, err := tx.Exec(ctx, `
		UPDATE governance_changes SET status=$3,result=$4,error_code=NULLIF($5,''),
			error_message=NULLIF($6,''),lease_owner=NULL,lease_until=NULL,finished_at=$7,
			updated_at=$8,revision=revision+1 WHERE id=$1 AND lease_owner=$2`,
		id, completion.Worker, completion.Status, string(resultJSON), completion.ErrorCode,
		completion.ErrorMessage, finished, completion.FinishedAt)
	if err != nil {
		return domain.GovernanceChange{}, postgresError("complete governance change", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.GovernanceChange{}, leaseLost("governance change")
	}
	if err := insertGovernanceEvent(ctx, tx, id, completion.Status, completion.Actor,
		governanceCompletionMessage(completion.Status), map[string]any{"errorCode": completion.ErrorCode}, completion.FinishedAt); err != nil {
		return domain.GovernanceChange{}, err
	}
	value, err := getGovernanceChangeTx(ctx, tx, completion.ID)
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.GovernanceChange{}, postgresError("commit governance completion", err)
	}
	return value, nil
}

func (p *Postgres) QueueRunbookFailureNotification(ctx context.Context, incidentID string, at time.Time) error {
	if p == nil || p.pool == nil {
		return unavailable("queue runbook failure notification")
	}
	if strings.TrimSpace(incidentID) == "" {
		return nil
	}
	id, err := lookupUUID(incidentID)
	if err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO notification_deliveries (
			id,incident_id,channel_id,event_type,status,attempt_count,next_attempt_at,created_at,updated_at
		)
		SELECT gen_random_uuid(),$1,id,'automation_failed','pending',0,$2,$2,$2
		FROM notification_channels WHERE enabled=true AND deleted_at IS NULL`, id, at)
	if err != nil {
		return postgresError("queue runbook failure notification", err)
	}
	return nil
}

func scanGovernanceChange(row rowScanner) (domain.GovernanceChange, error) {
	var value domain.GovernanceChange
	var platform string
	var valuesJSON, beforeJSON, afterJSON, rollbackJSON, resultJSON []byte
	var scheduledFor, decidedAt, startedAt, finishedAt, leaseUntil pgtype.Timestamptz
	if err := row.Scan(&value.ID, &value.SuggestionID, &value.IncidentID, &value.InstanceID,
		&value.InstanceName, &platform, &value.ResourceID, &value.ResourceName, &value.ResourceKind,
		&value.ActionType, &value.FormID, &value.ActionID, &value.ActionLabel, &value.ExpectedRevision,
		&valuesJSON, &beforeJSON, &afterJSON, &rollbackJSON, &value.Status, &scheduledFor,
		&value.MaintenanceWindowID, &value.AutoRollback, &value.RequestedBy, &value.ApprovedBy,
		&value.RejectedBy, &value.Revision, &value.ErrorCode, &value.ErrorMessage, &resultJSON,
		&value.RequestedAt, &decidedAt, &startedAt, &finishedAt, &value.UpdatedAt,
		&value.LeaseOwner, &leaseUntil); err != nil {
		return domain.GovernanceChange{}, err
	}
	value.Platform = domain.PlatformKind(platform)
	for payload, target := range map[*[]byte]*map[string]any{
		&valuesJSON: &value.Values, &beforeJSON: &value.BeforeValues, &afterJSON: &value.AfterValues,
		&rollbackJSON: &value.RollbackValues, &resultJSON: &value.Result,
	} {
		if err := json.Unmarshal(*payload, target); err != nil {
			return domain.GovernanceChange{}, unavailable("decode governance change")
		}
	}
	if scheduledFor.Valid {
		copy := scheduledFor.Time
		value.ScheduledFor = &copy
	}
	if decidedAt.Valid {
		copy := decidedAt.Time
		value.DecidedAt = &copy
	}
	if startedAt.Valid {
		copy := startedAt.Time
		value.StartedAt = &copy
	}
	if finishedAt.Valid {
		copy := finishedAt.Time
		value.FinishedAt = &copy
	}
	if leaseUntil.Valid {
		copy := leaseUntil.Time
		value.LeaseUntil = &copy
	}
	return value, nil
}

func insertGovernanceEvent(ctx context.Context, tx pgx.Tx, changeID pgtype.UUID, eventType, actor, message string, details map[string]any, at time.Time) error {
	detailsJSON, _ := json.Marshal(nonNilMap(details))
	if _, err := tx.Exec(ctx, `INSERT INTO governance_change_events (change_id,event_type,actor,message,details,occurred_at) VALUES ($1,$2,$3,$4,$5,$6)`, changeID, eventType, actor, message, string(detailsJSON), at); err != nil {
		return postgresError("insert governance change event", err)
	}
	return nil
}

func (p *Postgres) listGovernanceEvents(ctx context.Context, changeID string) ([]domain.GovernanceChangeEvent, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,change_id::text,event_type,actor,message,details,occurred_at FROM governance_change_events WHERE change_id=$1 ORDER BY occurred_at,id`, mustLookupUUID(changeID))
	if err != nil {
		return nil, postgresError("list governance change events", err)
	}
	defer rows.Close()
	return scanGovernanceEvents(rows)
}

func scanGovernanceEvents(rows pgx.Rows) ([]domain.GovernanceChangeEvent, error) {
	result := make([]domain.GovernanceChangeEvent, 0)
	for rows.Next() {
		var value domain.GovernanceChangeEvent
		var detailsJSON []byte
		if err := rows.Scan(&value.ID, &value.ChangeID, &value.Type, &value.Actor, &value.Message, &detailsJSON, &value.OccurredAt); err != nil {
			return nil, postgresError("scan governance change event", err)
		}
		if err := json.Unmarshal(detailsJSON, &value.Details); err != nil {
			return nil, unavailable("decode governance change event")
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate governance change events", err)
	}
	return result, nil
}
