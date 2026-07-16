package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const managementApprovalColumns = `
	a.id::text, a.instance_id::text, i.name, i.kind,
	a.resource_id::text, a.resource_name, a.form_id, a.form_label,
	a.requested_by, COALESCE(a.decided_by, ''), a.status, a.expected_revision,
	a.values, a.preview, a.result, COALESCE(a.error_code, ''), COALESCE(a.error_message, ''),
	a.revision, a.requested_at, a.decided_at, a.started_at, a.finished_at`

func (p *Postgres) CreateManagementApproval(ctx context.Context, approval domain.ManagementApproval) (domain.ManagementApproval, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementApproval{}, unavailable("create management approval")
	}
	id, err := createUUID(approval.ID)
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	instanceID, err := lookupUUID(approval.InstanceID)
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	resourceID, err := lookupUUID(approval.ResourceID)
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	values, preview, err := encodeApprovalPayload(approval)
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	requestedAt := nonZeroTime(approval.RequestedAt)
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.ManagementApproval{}, postgresError("create management approval", err)
	}
	defer rollback(tx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO management_approvals (
			id, instance_id, resource_id, form_id, form_label, resource_name,
			requested_by, status, expected_revision, values, preview, requested_at
		)
		SELECT $1, $2, resource.id, $4, $5, $6,
			$7, 'pending', $8, $9::jsonb, $10::jsonb, $11
		FROM external_resources resource
		WHERE resource.id = $3
		  AND resource.instance_id = $2
		  AND resource.deleted_at IS NULL`, id, instanceID, resourceID, approval.FormID,
		approval.FormLabel, approval.ResourceName, approval.RequestedBy, approval.ExpectedRevision,
		string(values), string(preview), requestedAt); err != nil {
		return domain.ManagementApproval{}, postgresError("insert management approval", err)
	}
	var inserted bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM management_approvals WHERE id = $1)`, id).Scan(&inserted); err != nil {
		return domain.ManagementApproval{}, postgresError("verify management approval", err)
	}
	if !inserted {
		return domain.ManagementApproval{}, notFound("create management approval resource")
	}
	if err := insertApprovalEvent(ctx, tx, id, domain.ManagementApprovalRequested, approval.RequestedBy, "已提交审批", requestedAt, nil); err != nil {
		return domain.ManagementApproval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementApproval{}, postgresError("commit management approval", err)
	}
	return p.GetManagementApproval(ctx, approval.ID)
}

func (p *Postgres) ListManagementApprovals(ctx context.Context, filter domain.ManagementApprovalFilter) ([]domain.ManagementApproval, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list management approvals")
	}
	var instanceID any
	if strings.TrimSpace(filter.InstanceID) != "" {
		value, err := lookupUUID(filter.InstanceID)
		if err != nil {
			return nil, err
		}
		instanceID = value
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+managementApprovalColumns+`
		FROM management_approvals a
		JOIN instances i ON i.id = a.instance_id
		WHERE ($1::text = '' OR a.status = $1)
		  AND ($2::uuid IS NULL OR a.instance_id = $2)
		ORDER BY a.requested_at DESC, a.id DESC
		LIMIT $3`, strings.TrimSpace(filter.Status), instanceID, limit)
	if err != nil {
		return nil, postgresError("list management approvals", err)
	}
	defer rows.Close()
	result := make([]domain.ManagementApproval, 0)
	for rows.Next() {
		approval, err := scanManagementApproval(rows)
		if err != nil {
			return nil, postgresError("scan management approval", err)
		}
		result = append(result, approval)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate management approvals", err)
	}
	if err := p.loadApprovalTimelines(ctx, result); err != nil {
		return nil, err
	}
	return result, nil
}

func (p *Postgres) GetManagementApproval(ctx context.Context, id string) (domain.ManagementApproval, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementApproval{}, unavailable("get management approval")
	}
	approvalID, err := lookupUUID(strings.TrimSpace(id))
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	approval, err := scanManagementApproval(p.pool.QueryRow(ctx, `
		SELECT `+managementApprovalColumns+`
		FROM management_approvals a
		JOIN instances i ON i.id = a.instance_id
		WHERE a.id = $1`, approvalID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ManagementApproval{}, notFound("get management approval")
	}
	if err != nil {
		return domain.ManagementApproval{}, postgresError("get management approval", err)
	}
	values := []domain.ManagementApproval{approval}
	if err := p.loadApprovalTimelines(ctx, values); err != nil {
		return domain.ManagementApproval{}, err
	}
	return values[0], nil
}

func (p *Postgres) DecideManagementApproval(ctx context.Context, id, decision, actor string, decidedAt time.Time) (domain.ManagementApproval, error) {
	if decision != domain.ManagementApprovalApproved && decision != domain.ManagementApprovalRejected {
		return domain.ManagementApproval{}, conflict("management approval decision")
	}
	return p.transitionManagementApproval(ctx, id, domain.ManagementApprovalPending, decision, actor, nonZeroTime(decidedAt), func(ctx context.Context, tx pgx.Tx, approvalID pgtype.UUID, at time.Time) error {
		tag, err := tx.Exec(ctx, `
			UPDATE management_approvals
			SET status = $2, decided_by = $3, decided_at = $4, revision = revision + 1
			WHERE id = $1 AND status = 'pending'`, approvalID, decision, strings.TrimSpace(actor), at)
		if err != nil {
			return postgresError("decide management approval", err)
		}
		if tag.RowsAffected() == 0 {
			return p.approvalTransitionError(ctx, tx, approvalID, domain.ManagementApprovalPending)
		}
		message := "审批已通过"
		if decision == domain.ManagementApprovalRejected {
			message = "审批已拒绝"
		}
		return insertApprovalEvent(ctx, tx, approvalID, decision, actor, message, at, nil)
	})
}

func (p *Postgres) BeginManagementApprovalExecution(ctx context.Context, id, actor string, startedAt time.Time) (domain.ManagementApproval, error) {
	return p.transitionManagementApproval(ctx, id, domain.ManagementApprovalApproved, domain.ManagementApprovalExecuting, actor, nonZeroTime(startedAt), func(ctx context.Context, tx pgx.Tx, approvalID pgtype.UUID, at time.Time) error {
		tag, err := tx.Exec(ctx, `
			UPDATE management_approvals
			SET status = 'executing', started_at = $2, revision = revision + 1
			WHERE id = $1 AND status = 'approved'`, approvalID, at)
		if err != nil {
			return postgresError("begin management approval execution", err)
		}
		if tag.RowsAffected() == 0 {
			return p.approvalTransitionError(ctx, tx, approvalID, domain.ManagementApprovalApproved)
		}
		return insertApprovalEvent(ctx, tx, approvalID, domain.ManagementApprovalExecuting, actor, "开始执行已批准变更", at, nil)
	})
}

func (p *Postgres) CompleteManagementApproval(ctx context.Context, completion domain.ManagementApprovalCompletion) (domain.ManagementApproval, error) {
	if completion.Status != domain.ManagementApprovalSucceeded && completion.Status != domain.ManagementApprovalFailed {
		return domain.ManagementApproval{}, conflict("complete management approval")
	}
	result, err := json.Marshal(nonNilMap(completion.Result))
	if err != nil {
		return domain.ManagementApproval{}, conflict("encode management approval result")
	}
	approvalID, err := lookupUUID(strings.TrimSpace(completion.ID))
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	finishedAt := nonZeroTime(completion.FinishedAt)
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.ManagementApproval{}, postgresError("complete management approval", err)
	}
	defer rollback(tx)
	tag, err := tx.Exec(ctx, `
		UPDATE management_approvals
		SET status = $2, result = $3::jsonb, error_code = NULLIF($4, ''),
			error_message = NULLIF($5, ''), finished_at = $6, revision = revision + 1
		WHERE id = $1 AND status = 'executing'`, approvalID, completion.Status, string(result),
		strings.TrimSpace(completion.ErrorCode), strings.TrimSpace(completion.ErrorMessage), finishedAt)
	if err != nil {
		return domain.ManagementApproval{}, postgresError("complete management approval", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ManagementApproval{}, p.approvalTransitionError(ctx, tx, approvalID, domain.ManagementApprovalExecuting)
	}
	message := "审批变更执行成功"
	if completion.Status == domain.ManagementApprovalFailed {
		message = "审批变更执行失败"
	}
	if err := insertApprovalEvent(ctx, tx, approvalID, completion.Status, completion.Actor, message, finishedAt, map[string]any{"errorCode": strings.TrimSpace(completion.ErrorCode)}); err != nil {
		return domain.ManagementApproval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementApproval{}, postgresError("commit management approval completion", err)
	}
	return p.GetManagementApproval(ctx, completion.ID)
}

func (p *Postgres) transitionManagementApproval(
	ctx context.Context,
	id, expected, target, actor string,
	at time.Time,
	transition func(context.Context, pgx.Tx, pgtype.UUID, time.Time) error,
) (domain.ManagementApproval, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementApproval{}, unavailable("transition management approval")
	}
	approvalID, err := lookupUUID(strings.TrimSpace(id))
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.ManagementApproval{}, postgresError("transition management approval", err)
	}
	defer rollback(tx)
	if err := transition(ctx, tx, approvalID, at); err != nil {
		return domain.ManagementApproval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementApproval{}, postgresError("commit management approval transition", err)
	}
	_ = expected
	_ = target
	return p.GetManagementApproval(ctx, id)
}

func (p *Postgres) approvalTransitionError(ctx context.Context, tx pgx.Tx, id pgtype.UUID, expected string) error {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM management_approvals WHERE id = $1`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("management approval")
	}
	if err != nil {
		return postgresError("inspect management approval transition", err)
	}
	return conflict("management approval is " + status + ", expected " + expected)
}

func (p *Postgres) ListTenantBudgets(ctx context.Context, instanceID string) ([]domain.TenantBudget, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list tenant budgets")
	}
	var id any
	if strings.TrimSpace(instanceID) != "" {
		value, err := lookupUUID(instanceID)
		if err != nil {
			return nil, err
		}
		id = value
	}
	rows, err := p.pool.Query(ctx, `
		SELECT resource_id::text, instance_id::text, tenant_external_id,
			amount_microunits::bigint, currency, period, warning_percent::double precision,
			revision, updated_by, updated_at
		FROM tenant_budgets
		WHERE ($1::uuid IS NULL OR instance_id = $1)
		ORDER BY instance_id, tenant_external_id`, id)
	if err != nil {
		return nil, postgresError("list tenant budgets", err)
	}
	defer rows.Close()
	result := make([]domain.TenantBudget, 0)
	for rows.Next() {
		var budget domain.TenantBudget
		if err := rows.Scan(&budget.ResourceID, &budget.InstanceID, &budget.TenantExternalID,
			&budget.AmountMicrounits, &budget.Currency, &budget.Period, &budget.WarningPercent,
			&budget.Revision, &budget.UpdatedBy, &budget.UpdatedAt); err != nil {
			return nil, postgresError("scan tenant budget", err)
		}
		result = append(result, budget)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate tenant budgets", err)
	}
	return result, nil
}

func (p *Postgres) UpsertTenantBudget(ctx context.Context, budget domain.TenantBudget) (domain.TenantBudget, error) {
	if p == nil || p.pool == nil {
		return domain.TenantBudget{}, unavailable("upsert tenant budget")
	}
	resourceID, err := lookupUUID(budget.ResourceID)
	if err != nil {
		return domain.TenantBudget{}, err
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.TenantBudget{}, postgresError("upsert tenant budget", err)
	}
	defer rollback(tx)
	var instanceID pgtype.UUID
	var tenantExternalID, kind string
	var deletedAt pgtype.Timestamptz
	err = tx.QueryRow(ctx, `
		SELECT instance_id, external_id, kind, deleted_at
		FROM external_resources
		WHERE id = $1
		FOR UPDATE`, resourceID).Scan(&instanceID, &tenantExternalID, &kind, &deletedAt)
	if errors.Is(err, pgx.ErrNoRows) || deletedAt.Valid || kind != "tenant_user" {
		return domain.TenantBudget{}, notFound("tenant budget resource")
	}
	if err != nil {
		return domain.TenantBudget{}, postgresError("lock tenant budget resource", err)
	}
	var currentRevision int64
	err = tx.QueryRow(ctx, `SELECT revision FROM tenant_budgets WHERE resource_id = $1 FOR UPDATE`, resourceID).Scan(&currentRevision)
	switch {
	case errors.Is(err, pgx.ErrNoRows) && budget.Revision == 0:
		currentRevision = 1
		_, err = tx.Exec(ctx, `
			INSERT INTO tenant_budgets (
				resource_id, instance_id, tenant_external_id, amount_microunits,
				currency, period, warning_percent, revision, updated_by, updated_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, 1, $8, $9)`, resourceID, instanceID,
			tenantExternalID, budget.AmountMicrounits, budget.Currency, budget.Period,
			budget.WarningPercent, budget.UpdatedBy, nonZeroTime(budget.UpdatedAt))
	case errors.Is(err, pgx.ErrNoRows):
		return domain.TenantBudget{}, conflict("tenant budget revision")
	case err != nil:
		return domain.TenantBudget{}, postgresError("lock tenant budget", err)
	case currentRevision != budget.Revision:
		return domain.TenantBudget{}, conflict("tenant budget revision")
	default:
		currentRevision++
		_, err = tx.Exec(ctx, `
			UPDATE tenant_budgets
			SET amount_microunits = $2, currency = $3, period = $4,
				warning_percent = $5, revision = revision + 1, updated_by = $6, updated_at = $7
			WHERE resource_id = $1`, resourceID, budget.AmountMicrounits, budget.Currency,
			budget.Period, budget.WarningPercent, budget.UpdatedBy, nonZeroTime(budget.UpdatedAt))
	}
	if err != nil {
		return domain.TenantBudget{}, postgresError("write tenant budget", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.TenantBudget{}, postgresError("commit tenant budget", err)
	}
	budget.InstanceID = instanceID.String()
	budget.TenantExternalID = tenantExternalID
	budget.Revision = currentRevision
	budget.UpdatedAt = nonZeroTime(budget.UpdatedAt)
	return budget, nil
}

func (p *Postgres) ListTenantEconomicSignals(ctx context.Context, filter domain.TenantOperationsFilter) ([]domain.TenantEconomicSignal, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list tenant economic signals")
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
		SELECT instance_id::text, tenant_key, COALESCE(credential_key, ''), source,
			date_trunc('day', occurred_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket_start,
			(date_trunc('day', occurred_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC') + interval '1 day' AS bucket_end,
			count(*)::bigint, count(*) FILTER (WHERE outcome = 'error')::bigint,
			COALESCE(sum(charge_microunits), 0)::bigint, COALESCE(sum(cost_microunits), 0)::bigint,
			bool_or(charge_microunits IS NOT NULL), bool_or(cost_microunits IS NOT NULL),
			false, COALESCE(max(NULLIF(currency, '')), 'USD')
		FROM request_observations
		WHERE tenant_key IS NOT NULL
		  AND occurred_at >= $1 AND occurred_at < $2
		  AND ($3::uuid IS NULL OR instance_id = $3)
		GROUP BY instance_id, tenant_key, credential_key, source, bucket_start
		UNION ALL
		SELECT instance_id::text, tenant_key, COALESCE(credential_key, ''), source_stream,
			bucket_start, bucket_end, GREATEST(COALESCE(requests, 0), COALESCE(attempts, 0)), COALESCE(errors, 0),
			COALESCE(charge_microunits, 0)::bigint, COALESCE(cost_microunits, 0)::bigint,
			'charge_microunits' = ANY(available_metrics), 'cost_microunits' = ANY(available_metrics),
			source_stream = 'tenant_margin_window', COALESCE(NULLIF(currency, ''), 'USD')
		FROM usage_buckets
		WHERE tenant_key IS NOT NULL
		  AND bucket_end > $1 AND bucket_start < $2
		  AND ($3::uuid IS NULL OR instance_id = $3)
		ORDER BY bucket_start, instance_id, tenant_key`, filter.From, filter.To, instanceID)
	if err != nil {
		return nil, postgresError("list tenant economic signals", err)
	}
	defer rows.Close()
	result := make([]domain.TenantEconomicSignal, 0)
	for rows.Next() {
		var signal domain.TenantEconomicSignal
		if err := rows.Scan(&signal.InstanceID, &signal.TenantExternalID, &signal.CredentialID,
			&signal.Source, &signal.BucketStart, &signal.BucketEnd, &signal.Requests, &signal.Errors,
			&signal.ChargeMicrounits, &signal.CostMicrounits, &signal.ChargeAvailable,
			&signal.CostAvailable, &signal.AggregateWindow, &signal.Currency); err != nil {
			return nil, postgresError("scan tenant economic signal", err)
		}
		result = append(result, signal)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("iterate tenant economic signals", err)
	}
	return result, nil
}

func encodeApprovalPayload(approval domain.ManagementApproval) ([]byte, []byte, error) {
	values, err := json.Marshal(nonNilMap(approval.Values))
	if err != nil {
		return nil, nil, conflict("encode management approval values")
	}
	preview, err := json.Marshal(approval.Preview)
	if err != nil {
		return nil, nil, conflict("encode management approval preview")
	}
	return values, preview, nil
}

func scanManagementApproval(row rowScanner) (domain.ManagementApproval, error) {
	var approval domain.ManagementApproval
	var values, preview, result []byte
	var decidedAt, startedAt, finishedAt pgtype.Timestamptz
	err := row.Scan(&approval.ID, &approval.InstanceID, &approval.InstanceName, &approval.Platform,
		&approval.ResourceID, &approval.ResourceName, &approval.FormID, &approval.FormLabel,
		&approval.RequestedBy, &approval.DecidedBy, &approval.Status, &approval.ExpectedRevision,
		&values, &preview, &result, &approval.ErrorCode, &approval.ErrorMessage,
		&approval.Revision, &approval.RequestedAt, &decidedAt, &startedAt, &finishedAt)
	if err != nil {
		return domain.ManagementApproval{}, err
	}
	if err := json.Unmarshal(values, &approval.Values); err != nil {
		return domain.ManagementApproval{}, err
	}
	if err := json.Unmarshal(preview, &approval.Preview); err != nil {
		return domain.ManagementApproval{}, err
	}
	if err := json.Unmarshal(result, &approval.Result); err != nil {
		return domain.ManagementApproval{}, err
	}
	if decidedAt.Valid {
		value := decidedAt.Time
		approval.DecidedAt = &value
	}
	if startedAt.Valid {
		value := startedAt.Time
		approval.StartedAt = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		approval.FinishedAt = &value
	}
	approval.Timeline = []domain.ManagementApprovalEvent{}
	return approval, nil
}

func (p *Postgres) loadApprovalTimelines(ctx context.Context, approvals []domain.ManagementApproval) error {
	if len(approvals) == 0 {
		return nil
	}
	ids := make([]string, 0, len(approvals))
	byID := make(map[string]int, len(approvals))
	for index := range approvals {
		ids = append(ids, approvals[index].ID)
		byID[approvals[index].ID] = index
		approvals[index].Timeline = []domain.ManagementApprovalEvent{}
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, approval_id::text, event_type, actor, COALESCE(message, ''), details, occurred_at
		FROM management_approval_events
		WHERE approval_id::text = ANY($1::text[])
		ORDER BY occurred_at, id`, ids)
	if err != nil {
		return postgresError("list management approval timeline", err)
	}
	defer rows.Close()
	for rows.Next() {
		var event domain.ManagementApprovalEvent
		var details []byte
		if err := rows.Scan(&event.ID, &event.ApprovalID, &event.Type, &event.Actor, &event.Message, &details, &event.OccurredAt); err != nil {
			return postgresError("scan management approval timeline", err)
		}
		if err := json.Unmarshal(details, &event.Details); err != nil {
			return unavailable("decode management approval timeline")
		}
		if index, exists := byID[event.ApprovalID]; exists {
			approvals[index].Timeline = append(approvals[index].Timeline, event)
		}
	}
	if err := rows.Err(); err != nil {
		return postgresError("iterate management approval timeline", err)
	}
	return nil
}

func insertApprovalEvent(ctx context.Context, tx pgx.Tx, id pgtype.UUID, eventType, actor, message string, occurredAt time.Time, details map[string]any) error {
	encoded, err := json.Marshal(nonNilMap(details))
	if err != nil {
		return conflict("encode management approval event")
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO management_approval_events (
			approval_id, event_type, actor, message, details, occurred_at
		) VALUES ($1, $2, $3, NULLIF($4, ''), $5::jsonb, $6)`, id, eventType,
		strings.TrimSpace(actor), strings.TrimSpace(message), string(encoded), nonZeroTime(occurredAt))
	if err != nil {
		return postgresError("insert management approval event", err)
	}
	return nil
}
