package store

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const alertIncidentColumns = `
	ai.id::text,
	ai.rule_id::text,
	ar.name,
	ar.rule_type,
	ai.fingerprint,
	ai.severity,
	ai.status,
	ai.title,
	ai.detail,
	COALESCE(ai.instance_id::text, ''),
	COALESCE(i.name, ''),
	COALESCE(ai.resource_kind, ''),
	ai.value,
	ai.threshold,
	ai.context,
	ai.first_triggered_at,
	ai.last_triggered_at,
	ai.occurrence_count,
	ai.acknowledged_at,
	COALESCE(ai.acknowledged_by, ''),
	ai.silenced_until,
	COALESCE(ai.silenced_by, ''),
	ai.resolved_at,
	ai.updated_at`

func (p *Postgres) ListAlertRules(ctx context.Context) ([]domain.AlertRule, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list alert rules")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT ar.id::text, ar.name, ar.rule_type, ar.severity, ar.enabled, ar.builtin,
			COALESCE(ar.instance_id::text, ''), COALESCE(i.name, ''),
			COALESCE(ar.stream, ''), COALESCE(ar.resource_kind, ''), COALESCE(ar.metric, ''),
			ar.threshold, ar.window_seconds, ar.consecutive_failures, ar.stale_after_seconds,
			ar.created_at, ar.updated_at
		FROM alert_rules ar
		LEFT JOIN instances i ON i.id = ar.instance_id
		WHERE ar.deleted_at IS NULL
		ORDER BY ar.builtin DESC, ar.rule_type, ar.name`)
	if err != nil {
		return nil, postgresError("list alert rules", err)
	}
	defer rows.Close()
	items := make([]domain.AlertRule, 0)
	for rows.Next() {
		rule, err := scanAlertRule(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate alert rules", err)
	}
	return items, nil
}

func (p *Postgres) GetAlertRule(ctx context.Context, id string) (domain.AlertRule, error) {
	if p == nil || p.pool == nil {
		return domain.AlertRule{}, unavailable("get alert rule")
	}
	ruleID, err := lookupUUID(id)
	if err != nil {
		return domain.AlertRule{}, err
	}
	return getAlertRule(ctx, p.pool, ruleID)
}

func (p *Postgres) CreateAlertRule(ctx context.Context, rule domain.AlertRule) (domain.AlertRule, error) {
	if p == nil || p.pool == nil {
		return domain.AlertRule{}, unavailable("create alert rule")
	}
	ruleID, err := createUUID(rule.ID)
	if err != nil {
		return domain.AlertRule{}, err
	}
	instanceID, err := nullableAlertUUID(rule.InstanceID)
	if err != nil {
		return domain.AlertRule{}, err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO alert_rules (
			id, name, rule_type, severity, enabled, builtin, instance_id, stream,
			resource_kind, metric, threshold, window_seconds, consecutive_failures,
			stale_after_seconds, created_at, updated_at
		)
		VALUES (
			$1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''),
			NULLIF($9, ''), NULLIF($10, ''), $11, $12, $13, $14, $15, $16
		)`, ruleID, rule.Name, rule.Type, rule.Severity, rule.Enabled, rule.Builtin,
		instanceID, rule.Stream, rule.ResourceKind, rule.Metric, rule.Threshold,
		rule.WindowSeconds, rule.ConsecutiveFailures, rule.StaleAfterSeconds,
		rule.CreatedAt, rule.UpdatedAt)
	if err != nil {
		return domain.AlertRule{}, postgresError("create alert rule", err)
	}
	return getAlertRule(ctx, p.pool, ruleID)
}

func (p *Postgres) UpdateAlertRule(ctx context.Context, rule domain.AlertRule) (domain.AlertRule, error) {
	if p == nil || p.pool == nil {
		return domain.AlertRule{}, unavailable("update alert rule")
	}
	ruleID, err := lookupUUID(rule.ID)
	if err != nil {
		return domain.AlertRule{}, err
	}
	instanceID, err := nullableAlertUUID(rule.InstanceID)
	if err != nil {
		return domain.AlertRule{}, err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE alert_rules
		SET name = $2,
			severity = $3,
			enabled = $4,
			instance_id = $5,
			stream = NULLIF($6, ''),
			resource_kind = NULLIF($7, ''),
			metric = NULLIF($8, ''),
			threshold = $9,
			window_seconds = $10,
			consecutive_failures = $11,
			stale_after_seconds = $12,
			updated_at = $13
		WHERE id = $1
		  AND deleted_at IS NULL`, ruleID, rule.Name, rule.Severity, rule.Enabled,
		instanceID, rule.Stream, rule.ResourceKind, rule.Metric, rule.Threshold,
		rule.WindowSeconds, rule.ConsecutiveFailures, rule.StaleAfterSeconds, rule.UpdatedAt)
	if err != nil {
		return domain.AlertRule{}, postgresError("update alert rule", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.AlertRule{}, notFound("alert rule")
	}
	return getAlertRule(ctx, p.pool, ruleID)
}

func (p *Postgres) ArchiveAlertRule(ctx context.Context, id string, at time.Time) error {
	if p == nil || p.pool == nil {
		return unavailable("archive alert rule")
	}
	ruleID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE alert_rules
		SET enabled = false, deleted_at = $2, updated_at = $2
		WHERE id = $1 AND deleted_at IS NULL`, ruleID, at)
	if err != nil {
		return postgresError("archive alert rule", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("alert rule")
	}
	return nil
}

func (p *Postgres) ListResourceRiskGroups(ctx context.Context, instanceID, kind string, sampleLimit int) ([]domain.ResourceRiskGroup, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list resource risk groups")
	}
	instanceParam, err := nullableAlertUUID(instanceID)
	if err != nil {
		return nil, err
	}
	if sampleLimit <= 0 {
		sampleLimit = 3
	}
	if sampleLimit > 10 {
		sampleLimit = 10
	}
	rows, err := p.pool.Query(ctx, `
		WITH risky AS (
			SELECT er.id, er.instance_id, er.kind, er.external_id, er.display_name,
				COALESCE(er.status, '') AS status, er.attributes, er.first_seen_at,
				er.last_seen_at, i.name AS instance_name,
				count(*) OVER (PARTITION BY er.instance_id, er.kind) AS group_count,
				row_number() OVER (
					PARTITION BY er.instance_id, er.kind
					ORDER BY er.last_seen_at DESC, er.display_name, er.id
				) AS sample_row
			FROM external_resources er
			JOIN instances i ON i.id = er.instance_id
			WHERE er.deleted_at IS NULL
			  AND ($1::uuid IS NULL OR er.instance_id = $1)
			  AND ($2::text = '' OR er.kind = $2)
			  AND (
				(er.kind = 'channel' AND (
					lower(COALESCE(er.status, '')) IN ('disabled', 'auto_disabled') OR
					er.attributes @> '{"enabled": false}'::jsonb
				)) OR
				(er.kind = 'account' AND (
					(COALESCE(er.status, '') <> '' AND lower(er.status) <> 'active') OR
					er.attributes @> '{"schedulable": false}'::jsonb
				)) OR
				(er.kind = 'auth_file' AND (
					(COALESCE(er.status, '') <> '' AND lower(er.status) NOT IN ('active', 'refreshing')) OR
					er.attributes @> '{"available": false}'::jsonb OR
					er.attributes @> '{"disabled": true}'::jsonb OR
					er.attributes @> '{"unavailable": true}'::jsonb
				)) OR
				(er.kind NOT IN ('channel', 'account', 'auth_file') AND
					lower(COALESCE(er.status, '')) IN ('disabled', 'auto_disabled', 'down', 'failed', 'error', 'unavailable', 'expired'))
			  )
		)
		SELECT id::text, instance_id::text, kind, external_id, display_name, status,
			attributes, first_seen_at, last_seen_at, instance_name, group_count
		FROM risky
		WHERE sample_row <= $3
		ORDER BY group_count DESC, instance_name, kind, sample_row`, instanceParam, strings.TrimSpace(kind), sampleLimit)
	if err != nil {
		return nil, postgresError("list resource risk groups", err)
	}
	defer rows.Close()
	type groupKey struct{ instanceID, kind string }
	byKey := map[groupKey]*domain.ResourceRiskGroup{}
	order := make([]groupKey, 0)
	for rows.Next() {
		var resource domain.ExternalResource
		var instanceName string
		var attributes []byte
		var count int
		if err := rows.Scan(&resource.ID, &resource.InstanceID, &resource.Kind, &resource.ExternalID,
			&resource.DisplayName, &resource.Status, &attributes, &resource.FirstSeenAt,
			&resource.LastSeenAt, &instanceName, &count); err != nil {
			return nil, postgresError("scan resource risk group", err)
		}
		if err := json.Unmarshal(attributes, &resource.Attributes); err != nil {
			return nil, unavailable("decode risk resource attributes")
		}
		resource.Assessment = domain.ResourceAssessment{Availability: "unavailable", NeedsAttention: true, Reasons: []string{"unavailable"}}
		key := groupKey{resource.InstanceID, resource.Kind}
		group := byKey[key]
		if group == nil {
			group = &domain.ResourceRiskGroup{InstanceID: resource.InstanceID, InstanceName: instanceName, Kind: resource.Kind, Count: count, Samples: []domain.ExternalResource{}}
			byKey[key] = group
			order = append(order, key)
		}
		group.Samples = append(group.Samples, resource)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate resource risk groups", err)
	}
	result := make([]domain.ResourceRiskGroup, 0, len(order))
	for _, key := range order {
		result = append(result, *byKey[key])
	}
	return result, nil
}

func (p *Postgres) ReconcileAlertSignals(ctx context.Context, evaluatedRuleIDs []string, signals []domain.AlertSignal, now time.Time) ([]domain.AlertIncident, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("reconcile alert signals")
	}
	evaluated := make(map[string]bool, len(evaluatedRuleIDs))
	for _, id := range evaluatedRuleIDs {
		if _, err := lookupUUID(id); err != nil {
			return nil, err
		}
		evaluated[id] = true
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, postgresError("begin alert reconciliation", err)
	}
	defer rollback(tx)

	expiredRows, err := tx.Query(ctx, `
		UPDATE alert_incidents
		SET status = CASE WHEN acknowledged_at IS NULL THEN 'open' ELSE 'acknowledged' END,
			silenced_until = NULL,
			silenced_by = NULL,
			updated_at = $1
		WHERE status = 'silenced'
		  AND silenced_until <= $1
		RETURNING id`, now)
	if err != nil {
		return nil, postgresError("expire alert silences", err)
	}
	var expiredIDs []pgtype.UUID
	for expiredRows.Next() {
		var id pgtype.UUID
		if err := expiredRows.Scan(&id); err != nil {
			expiredRows.Close()
			return nil, postgresError("scan expired alert silence", err)
		}
		expiredIDs = append(expiredIDs, id)
	}
	if err := expiredRows.Err(); err != nil {
		expiredRows.Close()
		return nil, postgresError("iterate expired alert silences", err)
	}
	expiredRows.Close()
	for _, id := range expiredIDs {
		if err := insertAlertTimeline(ctx, tx, id, "unsilenced", "system", "静默期已结束，告警重新进入待处理队列", nil, now); err != nil {
			return nil, err
		}
	}

	rows, err := tx.Query(ctx, `
		SELECT `+alertIncidentColumns+`
		FROM alert_incidents ai
		JOIN alert_rules ar ON ar.id = ai.rule_id
		LEFT JOIN instances i ON i.id = ai.instance_id
		WHERE ai.resolved_at IS NULL
		FOR UPDATE OF ai`)
	if err != nil {
		return nil, postgresError("lock active alert incidents", err)
	}
	active := map[string]domain.AlertIncident{}
	for rows.Next() {
		incident, err := scanAlertIncident(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		active[incident.Fingerprint] = incident
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, postgresError("iterate active alert incidents", err)
	}
	rows.Close()

	byFingerprint := make(map[string]domain.AlertSignal, len(signals))
	for _, signal := range signals {
		byFingerprint[signal.Fingerprint] = signal
	}
	fingerprints := make([]string, 0, len(byFingerprint))
	for fingerprint := range byFingerprint {
		fingerprints = append(fingerprints, fingerprint)
	}
	sort.Strings(fingerprints)
	changedIDs := make([]pgtype.UUID, 0)
	for _, fingerprint := range fingerprints {
		signal := byFingerprint[fingerprint]
		contextJSON, err := json.Marshal(nonNilMap(signal.Context))
		if err != nil {
			return nil, conflict("encode alert context")
		}
		if incident, exists := active[fingerprint]; exists {
			incidentID, _ := lookupUUID(incident.ID)
			_, err := tx.Exec(ctx, `
				UPDATE alert_incidents
				SET severity = $2, title = $3, detail = $4, value = $5, threshold = $6,
					context = $7, last_triggered_at = $8,
					occurrence_count = occurrence_count + 1, updated_at = $8
				WHERE id = $1`, incidentID, signal.Severity, signal.Title, signal.Detail,
				signal.Value, signal.Threshold, contextJSON, now)
			if err != nil {
				return nil, postgresError("update active alert incident", err)
			}
			if incident.Detail != signal.Detail || incident.LastTriggeredAt.Before(now.Add(-15*time.Minute)) {
				if err := insertAlertTimeline(ctx, tx, incidentID, "repeated", "system", "告警条件仍然成立", map[string]any{"value": signal.Value, "threshold": signal.Threshold}, now); err != nil {
					return nil, err
				}
			}
			continue
		}
		ruleID, err := lookupUUID(signal.RuleID)
		if err != nil {
			return nil, err
		}
		instanceID, err := nullableAlertUUID(signal.InstanceID)
		if err != nil {
			return nil, err
		}
		var incidentID pgtype.UUID
		err = tx.QueryRow(ctx, `
			INSERT INTO alert_incidents (
				id, rule_id, fingerprint, severity, status, title, detail, instance_id,
				resource_kind, value, threshold, context, first_triggered_at,
				last_triggered_at, occurrence_count, updated_at
			)
			VALUES (
				gen_random_uuid(), $1, $2, $3, 'open', $4, $5, $6,
				NULLIF($7, ''), $8, $9, $10, $11, $11, 1, $11
			)
			RETURNING id`, ruleID, signal.Fingerprint, signal.Severity, signal.Title,
			signal.Detail, instanceID, signal.ResourceKind, signal.Value, signal.Threshold,
			contextJSON, now).Scan(&incidentID)
		if err != nil {
			return nil, postgresError("create alert incident", err)
		}
		if err := insertAlertTimeline(ctx, tx, incidentID, "opened", "system", "检测到告警条件，事件已创建", map[string]any{"value": signal.Value, "threshold": signal.Threshold}, now); err != nil {
			return nil, err
		}
		if err := queueIncidentNotifications(ctx, tx, incidentID, "opened", now); err != nil {
			return nil, err
		}
		changedIDs = append(changedIDs, incidentID)
	}

	for fingerprint, incident := range active {
		if !evaluated[incident.RuleID] {
			continue
		}
		if _, exists := byFingerprint[fingerprint]; exists {
			continue
		}
		incidentID, _ := lookupUUID(incident.ID)
		_, err := tx.Exec(ctx, `
			UPDATE alert_incidents
			SET status = 'resolved', resolved_at = $2, updated_at = $2
			WHERE id = $1 AND resolved_at IS NULL`, incidentID, now)
		if err != nil {
			return nil, postgresError("resolve alert incident", err)
		}
		if err := insertAlertTimeline(ctx, tx, incidentID, "resolved", "system", "告警条件已恢复", nil, now); err != nil {
			return nil, err
		}
		if err := queueIncidentNotifications(ctx, tx, incidentID, "resolved", now); err != nil {
			return nil, err
		}
		changedIDs = append(changedIDs, incidentID)
	}

	changed := make([]domain.AlertIncident, 0, len(changedIDs))
	for _, id := range changedIDs {
		incident, err := getAlertIncident(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		changed = append(changed, incident)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, postgresError("commit alert reconciliation", err)
	}
	return changed, nil
}

func (p *Postgres) ListAlertIncidents(ctx context.Context, filter domain.AlertIncidentFilter) (domain.AlertIncidentPage, error) {
	if p == nil || p.pool == nil {
		return domain.AlertIncidentPage{}, unavailable("list alert incidents")
	}
	instanceID, err := nullableAlertUUID(filter.InstanceID)
	if err != nil {
		return domain.AlertIncidentPage{}, err
	}
	query := strings.TrimSpace(filter.Query)
	rows, err := p.pool.Query(ctx, `
		SELECT `+alertIncidentColumns+`
		FROM alert_incidents ai
		JOIN alert_rules ar ON ar.id = ai.rule_id
		LEFT JOIN instances i ON i.id = ai.instance_id
		WHERE (
			$1::text IN ('', 'all') OR
			($1::text = 'active' AND ai.status <> 'resolved') OR
			($1::text NOT IN ('', 'all', 'active') AND ai.status = $1)
		)
		  AND ($2::text = '' OR ai.severity = $2)
		  AND ($3::text = '' OR ar.rule_type = $3)
		  AND ($4::uuid IS NULL OR ai.instance_id = $4)
		  AND ($5::text = '' OR ai.title ILIKE '%' || $5 || '%' OR ai.detail ILIKE '%' || $5 || '%' OR i.name ILIKE '%' || $5 || '%')
		ORDER BY (ai.status = 'resolved'), ai.updated_at DESC`, filter.Status, filter.Severity,
		filter.RuleType, instanceID, query)
	if err != nil {
		return domain.AlertIncidentPage{}, postgresError("list alert incidents", err)
	}
	defer rows.Close()
	items := make([]domain.AlertIncident, 0)
	for rows.Next() {
		incident, err := scanAlertIncident(rows)
		if err != nil {
			return domain.AlertIncidentPage{}, err
		}
		items = append(items, incident)
	}
	if err := rows.Err(); err != nil {
		return domain.AlertIncidentPage{}, postgresError("iterate alert incidents", err)
	}
	summary := summarizeAlertIncidents(items)
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := max(filter.Offset, 0)
	total := len(items)
	start := min(offset, total)
	end := min(start+limit, total)
	return domain.AlertIncidentPage{Items: items[start:end], Summary: summary, Pagination: domain.Pagination{Offset: offset, Limit: limit, Total: total, HasMore: end < total}}, nil
}

func (p *Postgres) GetAlertIncident(ctx context.Context, id string) (domain.AlertIncident, error) {
	if p == nil || p.pool == nil {
		return domain.AlertIncident{}, unavailable("get alert incident")
	}
	incidentID, err := lookupUUID(id)
	if err != nil {
		return domain.AlertIncident{}, err
	}
	return getAlertIncident(ctx, p.pool, incidentID)
}

func (p *Postgres) ListAlertTimeline(ctx context.Context, incidentID string) ([]domain.AlertTimelineEvent, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list alert timeline")
	}
	id, err := lookupUUID(incidentID)
	if err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, incident_id::text, event_type, actor, message, details, occurred_at
		FROM alert_timeline_events
		WHERE incident_id = $1
		ORDER BY occurred_at DESC, id DESC`, id)
	if err != nil {
		return nil, postgresError("list alert timeline", err)
	}
	defer rows.Close()
	items := make([]domain.AlertTimelineEvent, 0)
	for rows.Next() {
		var event domain.AlertTimelineEvent
		var details []byte
		if err := rows.Scan(&event.ID, &event.IncidentID, &event.Type, &event.Actor, &event.Message, &details, &event.OccurredAt); err != nil {
			return nil, postgresError("scan alert timeline", err)
		}
		if err := json.Unmarshal(details, &event.Details); err != nil {
			return nil, unavailable("decode alert timeline details")
		}
		items = append(items, event)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate alert timeline", err)
	}
	if len(items) == 0 {
		var exists bool
		if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert_incidents WHERE id = $1)`, id).Scan(&exists); err != nil {
			return nil, postgresError("check alert incident", err)
		}
		if !exists {
			return nil, notFound("alert incident")
		}
	}
	return items, nil
}

func (p *Postgres) AcknowledgeAlertIncident(ctx context.Context, id, actor string, now time.Time) (domain.AlertIncident, error) {
	return p.transitionAlertIncident(ctx, id, func(ctx context.Context, tx pgx.Tx, incidentID pgtype.UUID) error {
		tag, err := tx.Exec(ctx, `
			UPDATE alert_incidents
			SET status = CASE WHEN status = 'silenced' THEN status ELSE 'acknowledged' END,
				acknowledged_at = $2, acknowledged_by = $3, updated_at = $2
			WHERE id = $1 AND resolved_at IS NULL`, incidentID, now, actor)
		if err != nil {
			return postgresError("acknowledge alert incident", err)
		}
		if tag.RowsAffected() == 0 {
			return conflict("acknowledge alert incident")
		}
		return insertAlertTimeline(ctx, tx, incidentID, "acknowledged", actor, "告警已确认，等待条件恢复", nil, now)
	})
}

func (p *Postgres) SilenceAlertIncident(ctx context.Context, id, actor string, until, now time.Time) (domain.AlertIncident, error) {
	return p.transitionAlertIncident(ctx, id, func(ctx context.Context, tx pgx.Tx, incidentID pgtype.UUID) error {
		tag, err := tx.Exec(ctx, `
			UPDATE alert_incidents
			SET status = 'silenced', silenced_until = $2, silenced_by = $3, updated_at = $4
			WHERE id = $1 AND resolved_at IS NULL`, incidentID, until, actor, now)
		if err != nil {
			return postgresError("silence alert incident", err)
		}
		if tag.RowsAffected() == 0 {
			return conflict("silence alert incident")
		}
		return insertAlertTimeline(ctx, tx, incidentID, "silenced", actor, "告警通知已静默", map[string]any{"until": until}, now)
	})
}

func (p *Postgres) ResolveAlertIncident(ctx context.Context, id, actor string, now time.Time) (domain.AlertIncident, error) {
	return p.transitionAlertIncident(ctx, id, func(ctx context.Context, tx pgx.Tx, incidentID pgtype.UUID) error {
		tag, err := tx.Exec(ctx, `
			UPDATE alert_incidents
			SET status = 'resolved', resolved_at = $2, updated_at = $2
			WHERE id = $1 AND resolved_at IS NULL`, incidentID, now)
		if err != nil {
			return postgresError("resolve alert incident", err)
		}
		if tag.RowsAffected() == 0 {
			return conflict("resolve alert incident")
		}
		if err := insertAlertTimeline(ctx, tx, incidentID, "resolved", actor, "告警已由操作员标记为恢复", nil, now); err != nil {
			return err
		}
		return queueIncidentNotifications(ctx, tx, incidentID, "resolved", now)
	})
}

func (p *Postgres) ListNotificationChannels(ctx context.Context) ([]domain.NotificationChannel, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list notification channels")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, name, channel_type, enabled, target, true, created_at, updated_at
		FROM notification_channels
		WHERE deleted_at IS NULL
		ORDER BY name`)
	if err != nil {
		return nil, postgresError("list notification channels", err)
	}
	defer rows.Close()
	items := make([]domain.NotificationChannel, 0)
	for rows.Next() {
		var channel domain.NotificationChannel
		if err := rows.Scan(&channel.ID, &channel.Name, &channel.Type, &channel.Enabled, &channel.Target, &channel.Configured, &channel.CreatedAt, &channel.UpdatedAt); err != nil {
			return nil, postgresError("scan notification channel", err)
		}
		items = append(items, channel)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate notification channels", err)
	}
	return items, nil
}

func (p *Postgres) GetNotificationChannelConfig(ctx context.Context, id string) (domain.NotificationChannel, domain.EncryptedCredential, error) {
	if p == nil || p.pool == nil {
		return domain.NotificationChannel{}, domain.EncryptedCredential{}, unavailable("get notification channel")
	}
	channelID, err := lookupUUID(id)
	if err != nil {
		return domain.NotificationChannel{}, domain.EncryptedCredential{}, err
	}
	var channel domain.NotificationChannel
	var config domain.EncryptedCredential
	err = p.pool.QueryRow(ctx, `
		SELECT id::text, name, channel_type, enabled, target, true, created_at, updated_at,
			ciphertext, data_nonce, wrapped_dek, wrap_nonce, key_version
		FROM notification_channels
		WHERE id = $1 AND deleted_at IS NULL`, channelID).Scan(&channel.ID, &channel.Name,
		&channel.Type, &channel.Enabled, &channel.Target, &channel.Configured,
		&channel.CreatedAt, &channel.UpdatedAt, &config.Ciphertext, &config.DataNonce,
		&config.WrappedKey, &config.WrapNonce, &config.KeyVersion)
	if err != nil {
		return domain.NotificationChannel{}, domain.EncryptedCredential{}, postgresError("get notification channel", err)
	}
	return channel, config, nil
}

func (p *Postgres) CreateNotificationChannel(ctx context.Context, channel domain.NotificationChannel, config domain.EncryptedCredential) (domain.NotificationChannel, error) {
	if p == nil || p.pool == nil {
		return domain.NotificationChannel{}, unavailable("create notification channel")
	}
	channelID, err := createUUID(channel.ID)
	if err != nil {
		return domain.NotificationChannel{}, err
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO notification_channels (
			id, name, channel_type, enabled, target, ciphertext, data_nonce,
			wrapped_dek, wrap_nonce, key_version, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		channelID, channel.Name, channel.Type, channel.Enabled, channel.Target,
		config.Ciphertext, config.DataNonce, config.WrappedKey, config.WrapNonce,
		config.KeyVersion, channel.CreatedAt, channel.UpdatedAt)
	if err != nil {
		return domain.NotificationChannel{}, postgresError("create notification channel", err)
	}
	channel.Configured = true
	return channel, nil
}

func (p *Postgres) UpdateNotificationChannel(ctx context.Context, channel domain.NotificationChannel, config *domain.EncryptedCredential) (domain.NotificationChannel, error) {
	if p == nil || p.pool == nil {
		return domain.NotificationChannel{}, unavailable("update notification channel")
	}
	channelID, err := lookupUUID(channel.ID)
	if err != nil {
		return domain.NotificationChannel{}, err
	}
	var tag pgconn.CommandTag
	if config == nil {
		tag, err = p.pool.Exec(ctx, `
			UPDATE notification_channels
			SET name = $2, enabled = $3, target = $4, updated_at = $5
			WHERE id = $1 AND deleted_at IS NULL`, channelID, channel.Name,
			channel.Enabled, channel.Target, channel.UpdatedAt)
	} else {
		tag, err = p.pool.Exec(ctx, `
			UPDATE notification_channels
			SET name = $2, enabled = $3, target = $4, ciphertext = $5,
				data_nonce = $6, wrapped_dek = $7, wrap_nonce = $8,
				key_version = $9, updated_at = $10
			WHERE id = $1 AND deleted_at IS NULL`, channelID, channel.Name,
			channel.Enabled, channel.Target, config.Ciphertext, config.DataNonce,
			config.WrappedKey, config.WrapNonce, config.KeyVersion, channel.UpdatedAt)
	}
	if err != nil {
		return domain.NotificationChannel{}, postgresError("update notification channel", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotificationChannel{}, notFound("notification channel")
	}
	channel.Configured = true
	return channel, nil
}

func (p *Postgres) ArchiveNotificationChannel(ctx context.Context, id string, now time.Time) error {
	if p == nil || p.pool == nil {
		return unavailable("archive notification channel")
	}
	channelID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("begin archive notification channel", err)
	}
	defer rollback(tx)
	tag, err := tx.Exec(ctx, `
		UPDATE notification_channels
		SET enabled = false, deleted_at = $2, updated_at = $2
		WHERE id = $1 AND deleted_at IS NULL`, channelID, now)
	if err != nil {
		return postgresError("archive notification channel", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("notification channel")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE notification_deliveries
		SET status = 'failed', error_code = 'channel_archived', lease_owner = NULL,
			lease_until = NULL, updated_at = $2
		WHERE channel_id = $1 AND status IN ('pending', 'sending')`, channelID, now); err != nil {
		return postgresError("fail archived channel deliveries", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit archive notification channel", err)
	}
	return nil
}

func (p *Postgres) QueueTestNotification(ctx context.Context, channelID string, now time.Time) (domain.NotificationDelivery, error) {
	if p == nil || p.pool == nil {
		return domain.NotificationDelivery{}, unavailable("queue test notification")
	}
	id, err := lookupUUID(channelID)
	if err != nil {
		return domain.NotificationDelivery{}, err
	}
	var deliveryID pgtype.UUID
	err = p.pool.QueryRow(ctx, `
		INSERT INTO notification_deliveries (
			id, channel_id, event_type, status, next_attempt_at, created_at, updated_at
		)
		SELECT gen_random_uuid(), id, 'test', 'pending', $2, $2, $2
		FROM notification_channels
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING id`, id, now).Scan(&deliveryID)
	if err != nil {
		return domain.NotificationDelivery{}, postgresError("queue test notification", err)
	}
	return getNotificationDelivery(ctx, p.pool, deliveryID)
}

func (p *Postgres) ListNotificationDeliveries(ctx context.Context, filter domain.NotificationDeliveryFilter) ([]domain.NotificationDelivery, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list notification deliveries")
	}
	channelID, err := nullableAlertUUID(filter.ChannelID)
	if err != nil {
		return nil, err
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `
		SELECT nd.id::text, COALESCE(nd.incident_id::text, ''), nd.channel_id::text,
			nc.name, nc.channel_type, nd.event_type, nd.status, nd.attempt_count,
			nd.next_attempt_at, nd.last_attempt_at, nd.delivered_at, nd.response_status,
			COALESCE(nd.error_code, ''), nd.created_at, nd.updated_at,
			COALESCE(nd.lease_owner, ''), nd.lease_until
		FROM notification_deliveries nd
		JOIN notification_channels nc ON nc.id = nd.channel_id
		WHERE ($1::text = '' OR nd.status = $1)
		  AND ($2::uuid IS NULL OR nd.channel_id = $2)
		ORDER BY nd.created_at DESC
		LIMIT $3`, filter.Status, channelID, limit)
	if err != nil {
		return nil, postgresError("list notification deliveries", err)
	}
	defer rows.Close()
	items := make([]domain.NotificationDelivery, 0)
	for rows.Next() {
		delivery, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, delivery)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate notification deliveries", err)
	}
	return items, nil
}

func (p *Postgres) ClaimNotificationDeliveries(ctx context.Context, worker string, limit int, lease time.Duration) ([]domain.NotificationDelivery, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("claim notification deliveries")
	}
	if limit <= 0 {
		return []domain.NotificationDelivery{}, nil
	}
	rows, err := p.pool.Query(ctx, `
		WITH picked AS (
			SELECT id
			FROM notification_deliveries
			WHERE (status = 'pending' AND next_attempt_at <= now())
			   OR (status = 'sending' AND lease_until <= now())
			ORDER BY next_attempt_at, created_at
			FOR UPDATE SKIP LOCKED
			LIMIT $2
		), updated AS (
			UPDATE notification_deliveries nd
			SET status = 'sending', attempt_count = attempt_count + 1,
				lease_owner = concat($1::text, ':', gen_random_uuid()::text),
				lease_until = now() + make_interval(secs => $3), updated_at = now()
			FROM picked
			WHERE nd.id = picked.id
			RETURNING nd.*
		)
		SELECT u.id::text, COALESCE(u.incident_id::text, ''), u.channel_id::text,
			nc.name, nc.channel_type, u.event_type, u.status, u.attempt_count,
			u.next_attempt_at, u.last_attempt_at, u.delivered_at, u.response_status,
			COALESCE(u.error_code, ''), u.created_at, u.updated_at,
			COALESCE(u.lease_owner, ''), u.lease_until
		FROM updated u
		JOIN notification_channels nc ON nc.id = u.channel_id`, worker, limit, durationSeconds(lease))
	if err != nil {
		return nil, postgresError("claim notification deliveries", err)
	}
	defer rows.Close()
	items := make([]domain.NotificationDelivery, 0)
	for rows.Next() {
		delivery, err := scanNotificationDelivery(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, delivery)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate claimed notification deliveries", err)
	}
	return items, nil
}

func (p *Postgres) CompleteNotificationDelivery(ctx context.Context, completion domain.NotificationDeliveryCompletion) error {
	if p == nil || p.pool == nil {
		return unavailable("complete notification delivery")
	}
	deliveryID, err := lookupUUID(completion.DeliveryID)
	if err != nil {
		return err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("begin notification completion", err)
	}
	defer rollback(tx)
	var incidentID pgtype.UUID
	var channelID pgtype.UUID
	var channelName string
	var status string
	var leaseOwner string
	err = tx.QueryRow(ctx, `
		SELECT nd.incident_id, nd.channel_id, nc.name, nd.status, COALESCE(nd.lease_owner, '')
		FROM notification_deliveries nd
		JOIN notification_channels nc ON nc.id = nd.channel_id
		WHERE nd.id = $1
		FOR UPDATE OF nd`, deliveryID).Scan(&incidentID, &channelID, &channelName, &status, &leaseOwner)
	if err != nil {
		return postgresError("lock notification delivery", err)
	}
	if status != "sending" || leaseOwner != completion.Worker {
		return leaseLost("complete notification delivery")
	}
	responseStatus := any(nil)
	if completion.ResponseStatus > 0 {
		responseStatus = completion.ResponseStatus
	}
	var nextStatus string
	var deliveredAt any
	var retryAt time.Time
	switch {
	case completion.Delivered:
		nextStatus = "delivered"
		deliveredAt = completion.AttemptedAt
		retryAt = completion.AttemptedAt
	case completion.RetryAt != nil:
		nextStatus = "pending"
		retryAt = *completion.RetryAt
	default:
		nextStatus = "failed"
		retryAt = completion.AttemptedAt
	}
	_, err = tx.Exec(ctx, `
		UPDATE notification_deliveries
		SET status = $2, next_attempt_at = $3, lease_owner = NULL, lease_until = NULL,
			last_attempt_at = $4, delivered_at = $5, response_status = $6,
			error_code = NULLIF($7, ''), updated_at = $4
		WHERE id = $1`, deliveryID, nextStatus, retryAt, completion.AttemptedAt,
		deliveredAt, responseStatus, completion.ErrorCode)
	if err != nil {
		return postgresError("complete notification delivery", err)
	}
	if incidentID.Valid && (completion.Delivered || completion.RetryAt == nil) {
		eventType := "notification_failed"
		message := "通知投递失败 " + channelName
		if completion.Delivered {
			eventType = "notification_delivered"
			message = "通知已送达 " + channelName
		}
		if err := insertAlertTimeline(ctx, tx, incidentID, eventType, "system", message, map[string]any{"channelId": channelID.String(), "errorCode": completion.ErrorCode}, completion.AttemptedAt); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit notification completion", err)
	}
	return nil
}

func (p *Postgres) transitionAlertIncident(ctx context.Context, id string, transition func(context.Context, pgx.Tx, pgtype.UUID) error) (domain.AlertIncident, error) {
	if p == nil || p.pool == nil {
		return domain.AlertIncident{}, unavailable("transition alert incident")
	}
	incidentID, err := lookupUUID(id)
	if err != nil {
		return domain.AlertIncident{}, err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.AlertIncident{}, postgresError("begin alert transition", err)
	}
	defer rollback(tx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert_incidents WHERE id = $1)`, incidentID).Scan(&exists); err != nil {
		return domain.AlertIncident{}, postgresError("check alert incident", err)
	}
	if !exists {
		return domain.AlertIncident{}, notFound("alert incident")
	}
	if err := transition(ctx, tx, incidentID); err != nil {
		return domain.AlertIncident{}, err
	}
	incident, err := getAlertIncident(ctx, tx, incidentID)
	if err != nil {
		return domain.AlertIncident{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.AlertIncident{}, postgresError("commit alert transition", err)
	}
	return incident, nil
}

func getAlertRule(ctx context.Context, db postgresQuerier, id pgtype.UUID) (domain.AlertRule, error) {
	row := db.QueryRow(ctx, `
		SELECT ar.id::text, ar.name, ar.rule_type, ar.severity, ar.enabled, ar.builtin,
			COALESCE(ar.instance_id::text, ''), COALESCE(i.name, ''),
			COALESCE(ar.stream, ''), COALESCE(ar.resource_kind, ''), COALESCE(ar.metric, ''),
			ar.threshold, ar.window_seconds, ar.consecutive_failures, ar.stale_after_seconds,
			ar.created_at, ar.updated_at
		FROM alert_rules ar
		LEFT JOIN instances i ON i.id = ar.instance_id
		WHERE ar.id = $1 AND ar.deleted_at IS NULL`, id)
	return scanAlertRule(row)
}

func scanAlertRule(row rowScanner) (domain.AlertRule, error) {
	var rule domain.AlertRule
	if err := row.Scan(&rule.ID, &rule.Name, &rule.Type, &rule.Severity, &rule.Enabled,
		&rule.Builtin, &rule.InstanceID, &rule.InstanceName, &rule.Stream,
		&rule.ResourceKind, &rule.Metric, &rule.Threshold, &rule.WindowSeconds,
		&rule.ConsecutiveFailures, &rule.StaleAfterSeconds, &rule.CreatedAt,
		&rule.UpdatedAt); err != nil {
		return domain.AlertRule{}, postgresError("scan alert rule", err)
	}
	return rule, nil
}

func getAlertIncident(ctx context.Context, db postgresQuerier, id pgtype.UUID) (domain.AlertIncident, error) {
	row := db.QueryRow(ctx, `
		SELECT `+alertIncidentColumns+`
		FROM alert_incidents ai
		JOIN alert_rules ar ON ar.id = ai.rule_id
		LEFT JOIN instances i ON i.id = ai.instance_id
		WHERE ai.id = $1`, id)
	return scanAlertIncident(row)
}

func scanAlertIncident(row rowScanner) (domain.AlertIncident, error) {
	var incident domain.AlertIncident
	var contextJSON []byte
	var acknowledgedAt pgtype.Timestamptz
	var silencedUntil pgtype.Timestamptz
	var resolvedAt pgtype.Timestamptz
	if err := row.Scan(&incident.ID, &incident.RuleID, &incident.RuleName, &incident.RuleType,
		&incident.Fingerprint, &incident.Severity, &incident.Status, &incident.Title,
		&incident.Detail, &incident.InstanceID, &incident.InstanceName, &incident.ResourceKind,
		&incident.Value, &incident.Threshold, &contextJSON, &incident.FirstTriggeredAt,
		&incident.LastTriggeredAt, &incident.OccurrenceCount, &acknowledgedAt,
		&incident.AcknowledgedBy, &silencedUntil, &incident.SilencedBy, &resolvedAt,
		&incident.UpdatedAt); err != nil {
		return domain.AlertIncident{}, postgresError("scan alert incident", err)
	}
	if err := json.Unmarshal(contextJSON, &incident.Context); err != nil {
		return domain.AlertIncident{}, unavailable("decode alert incident context")
	}
	if acknowledgedAt.Valid {
		value := acknowledgedAt.Time
		incident.AcknowledgedAt = &value
	}
	if silencedUntil.Valid {
		value := silencedUntil.Time
		incident.SilencedUntil = &value
	}
	if resolvedAt.Valid {
		value := resolvedAt.Time
		incident.ResolvedAt = &value
	}
	return incident, nil
}

func insertAlertTimeline(ctx context.Context, tx pgx.Tx, incidentID pgtype.UUID, eventType, actor, message string, details map[string]any, at time.Time) error {
	encoded, err := json.Marshal(nonNilMap(details))
	if err != nil {
		return conflict("encode alert timeline")
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO alert_timeline_events (incident_id, event_type, actor, message, details, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, incidentID, eventType, actor, message, encoded, at)
	if err != nil {
		return postgresError("insert alert timeline", err)
	}
	return nil
}

func queueIncidentNotifications(ctx context.Context, tx pgx.Tx, incidentID pgtype.UUID, eventType string, now time.Time) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO notification_deliveries (
			id, incident_id, channel_id, event_type, status, next_attempt_at, created_at, updated_at
		)
		SELECT gen_random_uuid(), $1, id, $2, 'pending', $3, $3, $3
		FROM notification_channels
		WHERE enabled = true AND deleted_at IS NULL`, incidentID, eventType, now)
	if err != nil {
		return postgresError("queue incident notifications", err)
	}
	return nil
}

func getNotificationDelivery(ctx context.Context, db postgresQuerier, id pgtype.UUID) (domain.NotificationDelivery, error) {
	row := db.QueryRow(ctx, `
		SELECT nd.id::text, COALESCE(nd.incident_id::text, ''), nd.channel_id::text,
			nc.name, nc.channel_type, nd.event_type, nd.status, nd.attempt_count,
			nd.next_attempt_at, nd.last_attempt_at, nd.delivered_at, nd.response_status,
			COALESCE(nd.error_code, ''), nd.created_at, nd.updated_at,
			COALESCE(nd.lease_owner, ''), nd.lease_until
		FROM notification_deliveries nd
		JOIN notification_channels nc ON nc.id = nd.channel_id
		WHERE nd.id = $1`, id)
	return scanNotificationDelivery(row)
}

func scanNotificationDelivery(row rowScanner) (domain.NotificationDelivery, error) {
	var delivery domain.NotificationDelivery
	var lastAttempt pgtype.Timestamptz
	var deliveredAt pgtype.Timestamptz
	var responseStatus pgtype.Int4
	var leaseUntil pgtype.Timestamptz
	if err := row.Scan(&delivery.ID, &delivery.IncidentID, &delivery.ChannelID,
		&delivery.ChannelName, &delivery.ChannelType, &delivery.EventType, &delivery.Status,
		&delivery.AttemptCount, &delivery.NextAttemptAt, &lastAttempt, &deliveredAt,
		&responseStatus, &delivery.ErrorCode, &delivery.CreatedAt, &delivery.UpdatedAt,
		&delivery.LeaseOwner, &leaseUntil); err != nil {
		return domain.NotificationDelivery{}, postgresError("scan notification delivery", err)
	}
	if lastAttempt.Valid {
		value := lastAttempt.Time
		delivery.LastAttemptAt = &value
	}
	if deliveredAt.Valid {
		value := deliveredAt.Time
		delivery.DeliveredAt = &value
	}
	if responseStatus.Valid {
		value := int(responseStatus.Int32)
		delivery.ResponseStatus = &value
	}
	if leaseUntil.Valid {
		delivery.LeaseUntil = leaseUntil.Time
	}
	return delivery, nil
}

func nullableAlertUUID(value string) (any, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	return lookupUUID(value)
}
