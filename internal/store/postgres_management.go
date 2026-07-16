package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgtype"
)

func (p *Postgres) StartManagementOperation(ctx context.Context, operation domain.ManagementOperation) error {
	if p == nil || p.pool == nil {
		return unavailable("start management operation")
	}
	if err := prepareManagementOperation(&operation); err != nil {
		return err
	}
	operationID, err := managementOperationUUID(operation.ID)
	if err != nil {
		return err
	}
	instanceID, err := lookupUUID(operation.InstanceID)
	if err != nil {
		return err
	}
	resourceID, err := lookupUUID(operation.ResourceID)
	if err != nil {
		return err
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return postgresError("begin management operation", err)
	}
	defer rollback(tx)
	if _, err := tx.Exec(ctx, `
		UPDATE management_operations
		SET status = 'failed',
			finished_at = GREATEST(started_at, $2),
			error_code = 'operation_abandoned',
			result = '{}'::jsonb
		WHERE resource_id = $1
		  AND status = 'running'
		  AND started_at <= $3`,
		resourceID,
		operation.StartedAt,
		operation.StartedAt.Add(-managementOperationStaleAfter),
	); err != nil {
		return postgresError("recover abandoned management operation", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO management_operations (
			id, instance_id, resource_id, actor, action, action_label, status, started_at
		)
		SELECT $1, $2, resource.id, $4, $5, $6, 'running', $7
		FROM external_resources resource
		WHERE resource.id = $3
		  AND resource.instance_id = $2`,
		operationID,
		instanceID,
		resourceID,
		operation.Actor,
		operation.Action,
		operation.ActionLabel,
		operation.StartedAt,
	)
	if err != nil {
		return postgresError("start management operation", err)
	}
	if tag.RowsAffected() != 1 {
		return notFound("start management operation")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit management operation start", err)
	}
	return nil
}

func (p *Postgres) CompleteManagementOperation(ctx context.Context, completion domain.ManagementOperationCompletion) error {
	if p == nil || p.pool == nil {
		return unavailable("complete management operation")
	}
	if err := prepareManagementOperationCompletion(&completion); err != nil {
		return err
	}
	operationID, err := managementOperationUUID(completion.OperationID)
	if err != nil {
		return err
	}
	result, err := json.Marshal(completion.Result)
	if err != nil {
		return unavailable("encode management operation result")
	}
	var httpStatus any
	if completion.HTTPStatus != nil {
		httpStatus = *completion.HTTPStatus
	}

	tag, err := p.pool.Exec(ctx, `
		UPDATE management_operations
		SET status = $2,
			http_status = $3,
			finished_at = $4,
			error_code = NULLIF($5, ''),
			result = $6::jsonb
		WHERE id = $1
		  AND status = 'running'`,
		operationID,
		completion.Status,
		httpStatus,
		completion.FinishedAt,
		completion.ErrorCode,
		string(result),
	)
	if err != nil {
		return postgresError("complete management operation", err)
	}
	if tag.RowsAffected() != 1 {
		return conflict("complete management operation")
	}
	return nil
}

func (p *Postgres) ListManagementOperations(ctx context.Context, resourceID string, limit int) ([]domain.ManagementOperation, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list management operations")
	}
	parsedResourceID, err := lookupUUID(resourceID)
	if err != nil {
		return nil, err
	}
	limit = normalizeManagementOperationLimit(limit)
	now := time.Now().UTC()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, postgresError("begin management operation list", err)
	}
	defer rollback(tx)
	if _, err := tx.Exec(ctx, `
		UPDATE management_operations
		SET status = 'failed',
			finished_at = GREATEST(started_at, $2),
			error_code = 'operation_abandoned',
			result = '{}'::jsonb
		WHERE resource_id = $1
		  AND status = 'running'
		  AND started_at <= $3`,
		parsedResourceID,
		now,
		now.Add(-managementOperationStaleAfter),
	); err != nil {
		return nil, postgresError("recover abandoned management operations before list", err)
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, instance_id::text, resource_id::text,
			actor, action, action_label, status, http_status,
			started_at, finished_at,
			CASE
				WHEN finished_at IS NULL THEN NULL
				ELSE floor(extract(epoch FROM (finished_at - started_at)) * 1000)::bigint
			END AS duration_ms,
			COALESCE(error_code, ''), result
		FROM management_operations
		WHERE resource_id = $1
		ORDER BY started_at DESC, id DESC
		LIMIT $2`, parsedResourceID, limit)
	if err != nil {
		return nil, postgresError("list management operations", err)
	}
	defer rows.Close()

	operations := make([]domain.ManagementOperation, 0, limit)
	for rows.Next() {
		operation, scanErr := scanManagementOperation(rows)
		if scanErr != nil {
			return nil, postgresError("scan management operation", scanErr)
		}
		operations = append(operations, operation)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list management operations", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return nil, postgresError("commit management operation list", err)
	}
	return operations, nil
}

type managementOperationScanner interface {
	Scan(...any) error
}

func scanManagementOperation(row managementOperationScanner) (domain.ManagementOperation, error) {
	var operation domain.ManagementOperation
	var httpStatus pgtype.Int4
	var finishedAt pgtype.Timestamptz
	var durationMS pgtype.Int8
	var result []byte
	if err := row.Scan(
		&operation.ID,
		&operation.InstanceID,
		&operation.ResourceID,
		&operation.Actor,
		&operation.Action,
		&operation.ActionLabel,
		&operation.Status,
		&httpStatus,
		&operation.StartedAt,
		&finishedAt,
		&durationMS,
		&operation.ErrorCode,
		&result,
	); err != nil {
		return domain.ManagementOperation{}, err
	}
	if httpStatus.Valid {
		value := int(httpStatus.Int32)
		operation.HTTPStatus = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		operation.FinishedAt = &value
	}
	if durationMS.Valid {
		value := durationMS.Int64
		operation.DurationMS = &value
	}
	if err := json.Unmarshal(result, &operation.Result); err != nil {
		return domain.ManagementOperation{}, fmt.Errorf("decode result: %w", err)
	}
	return operation, nil
}

func managementOperationUUID(value string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil || !id.Valid {
		return pgtype.UUID{}, conflict("management operation identity")
	}
	return id, nil
}
