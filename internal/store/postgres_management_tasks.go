package store

import (
	"context"
	"errors"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const managementTaskSelect = `
	SELECT t.id::text, t.actor, t.action, t.action_label, t.status,
		t.concurrency_limit, t.created_at, t.started_at, t.finished_at,
		COALESCE(summary.total, 0)::int,
		COALESCE(summary.queued, 0)::int,
		COALESCE(summary.running, 0)::int,
		COALESCE(summary.succeeded, 0)::int,
		COALESCE(summary.failed, 0)::int,
		COALESCE(summary.canceled, 0)::int
	FROM management_tasks t
	LEFT JOIN LATERAL (
		SELECT count(*) AS total,
			count(*) FILTER (WHERE status = 'queued') AS queued,
			count(*) FILTER (WHERE status = 'running') AS running,
			count(*) FILTER (WHERE status = 'succeeded') AS succeeded,
			count(*) FILTER (WHERE status = 'failed') AS failed,
			count(*) FILTER (WHERE status = 'canceled') AS canceled
		FROM management_task_items
		WHERE task_id = t.id
	) summary ON true`

func (p *Postgres) CreateManagementTask(ctx context.Context, task domain.ManagementTask, items []domain.ManagementTaskItem) (domain.ManagementTask, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementTask{}, unavailable("create management task")
	}
	if err := prepareManagementTask(&task, items); err != nil {
		return domain.ManagementTask{}, err
	}
	taskID, err := managementOperationUUID(task.ID)
	if err != nil {
		return domain.ManagementTask{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.ManagementTask{}, postgresError("begin management task", err)
	}
	defer rollback(tx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO management_tasks (
			id, actor, action, action_label, status, concurrency_limit, created_at
		) VALUES ($1, $2, $3, $4, 'queued', $5, $6)`,
		taskID, task.Actor, task.Action, task.ActionLabel, task.ConcurrencyLimit, task.CreatedAt,
	); err != nil {
		return domain.ManagementTask{}, postgresError("create management task", err)
	}
	batch := &pgx.Batch{}
	for _, item := range items {
		itemID, parseErr := managementOperationUUID(item.ID)
		if parseErr != nil {
			return domain.ManagementTask{}, parseErr
		}
		resourceID, parseErr := lookupUUID(item.ResourceID)
		if parseErr != nil {
			return domain.ManagementTask{}, parseErr
		}
		batch.Queue(`
			INSERT INTO management_task_items (
				id, task_id, resource_id, position, status,
				resource_snapshot_id, resource_name, instance_snapshot_id,
				instance_name, platform, resource_kind
			)
			SELECT $1, $2, resource.id, $4, 'queued',
				resource.id, resource.display_name, instance.id,
				instance.name, instance.kind, resource.kind
			FROM external_resources resource
			JOIN instances instance ON instance.id = resource.instance_id
			WHERE resource.id = $3 AND resource.deleted_at IS NULL`, itemID, taskID, resourceID, item.Position)
	}
	results := tx.SendBatch(ctx, batch)
	for range items {
		tag, execErr := results.Exec()
		if execErr != nil {
			_ = results.Close()
			return domain.ManagementTask{}, postgresError("create management task item", execErr)
		}
		if tag.RowsAffected() != 1 {
			_ = results.Close()
			return domain.ManagementTask{}, notFound("create management task item")
		}
	}
	if err := results.Close(); err != nil {
		return domain.ManagementTask{}, postgresError("finish management task items", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementTask{}, postgresError("commit management task", err)
	}
	return p.GetManagementTask(ctx, task.ID)
}

func (p *Postgres) ListManagementTasks(ctx context.Context, limit int) ([]domain.ManagementTask, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list management tasks")
	}
	limit = normalizeManagementTaskLimit(limit)
	rows, err := p.pool.Query(ctx, managementTaskSelect+`
		ORDER BY t.created_at DESC, t.id DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, postgresError("list management tasks", err)
	}
	defer rows.Close()
	tasks := make([]domain.ManagementTask, 0, limit)
	for rows.Next() {
		task, scanErr := scanManagementTask(rows)
		if scanErr != nil {
			return nil, postgresError("scan management task", scanErr)
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list management tasks", err)
	}
	return tasks, nil
}

func (p *Postgres) GetManagementTask(ctx context.Context, id string) (domain.ManagementTask, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementTask{}, unavailable("get management task")
	}
	taskID, err := lookupUUID(id)
	if err != nil {
		return domain.ManagementTask{}, err
	}
	task, err := scanManagementTask(p.pool.QueryRow(ctx, managementTaskSelect+` WHERE t.id = $1`, taskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ManagementTask{}, notFound("get management task")
	}
	if err != nil {
		return domain.ManagementTask{}, postgresError("get management task", err)
	}
	rows, err := p.pool.Query(ctx, `
		SELECT item.id::text, item.task_id::text, item.resource_snapshot_id::text,
			item.resource_name, item.instance_snapshot_id::text, item.instance_name, item.platform,
			item.resource_kind, item.position, item.status, item.attempts,
			item.started_at, item.finished_at, COALESCE(item.error_code, '')
		FROM management_task_items item
		WHERE item.task_id = $1
		ORDER BY item.position`, taskID)
	if err != nil {
		return domain.ManagementTask{}, postgresError("list management task items", err)
	}
	defer rows.Close()
	task.Items = make([]domain.ManagementTaskItem, 0, task.Summary.Total)
	for rows.Next() {
		item, scanErr := scanManagementTaskItem(rows)
		if scanErr != nil {
			return domain.ManagementTask{}, postgresError("scan management task item", scanErr)
		}
		task.Items = append(task.Items, item)
	}
	if err := rows.Err(); err != nil {
		return domain.ManagementTask{}, postgresError("list management task items", err)
	}
	return task, nil
}

func (p *Postgres) ClaimManagementTask(ctx context.Context, worker string, lease time.Duration) (domain.ManagementTask, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementTask{}, unavailable("claim management task")
	}
	if worker == "" || lease <= 0 {
		return domain.ManagementTask{}, conflict("management task lease")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.ManagementTask{}, postgresError("begin management task claim", err)
	}
	defer rollback(tx)
	// Every task mutation locks task rows before item rows to avoid a recovery/cancel deadlock.
	lockedTaskRows, err := tx.Query(ctx, `
		SELECT id
		FROM management_tasks
		WHERE status IN ('queued', 'running', 'cancel_requested')
		  AND (lease_until IS NULL OR lease_until <= now())
		ORDER BY id
		FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return domain.ManagementTask{}, postgresError("lock recoverable management tasks", err)
	}
	lockedTaskIDs := make([]pgtype.UUID, 0)
	for lockedTaskRows.Next() {
		var id pgtype.UUID
		if err := lockedTaskRows.Scan(&id); err != nil {
			lockedTaskRows.Close()
			return domain.ManagementTask{}, postgresError("scan recoverable management task", err)
		}
		lockedTaskIDs = append(lockedTaskIDs, id)
	}
	if err := lockedTaskRows.Err(); err != nil {
		lockedTaskRows.Close()
		return domain.ManagementTask{}, postgresError("lock recoverable management tasks", err)
	}
	lockedTaskRows.Close()
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items item
		SET status = CASE
				WHEN task.status <> 'cancel_requested'
					AND item.resource_id IS NOT NULL
					AND task.action = ANY($1::text[]) THEN 'queued'
				ELSE 'failed'
			END,
			lease_owner = NULL,
			lease_until = NULL,
			started_at = CASE
				WHEN task.status <> 'cancel_requested'
					AND item.resource_id IS NOT NULL
					AND task.action = ANY($1::text[]) THEN NULL
				ELSE item.started_at
			END,
			finished_at = CASE
				WHEN task.status <> 'cancel_requested'
					AND item.resource_id IS NOT NULL
					AND task.action = ANY($1::text[]) THEN NULL
				ELSE now()
			END,
			error_code = CASE
				WHEN task.status <> 'cancel_requested'
					AND item.resource_id IS NOT NULL
					AND task.action = ANY($1::text[]) THEN NULL
				ELSE 'execution_outcome_unknown'
			END
		FROM management_tasks task
		WHERE task.id = item.task_id
		  AND task.id = ANY($2::uuid[])
		  AND task.status IN ('queued', 'running', 'cancel_requested')
		  AND item.status = 'running'
		  AND (item.lease_until IS NULL OR item.lease_until <= now())`, managementTaskReplaySafeActions[:], lockedTaskIDs); err != nil {
		return domain.ManagementTask{}, postgresError("recover management task items", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items item
		SET status = 'canceled', finished_at = now(), error_code = NULL,
			lease_owner = NULL, lease_until = NULL
		FROM management_tasks task
		WHERE task.id = item.task_id
		  AND task.id = ANY($1::uuid[])
		  AND task.status IN ('queued', 'running', 'cancel_requested')
		  AND item.status = 'queued'
		  AND (task.status = 'cancel_requested' OR item.resource_id IS NULL)`, lockedTaskIDs); err != nil {
		return domain.ManagementTask{}, postgresError("cancel unrunnable management task items", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items item
		SET status = 'failed', finished_at = now(), error_code = 'retry_limit_exceeded',
			lease_owner = NULL, lease_until = NULL
		FROM management_tasks task
		WHERE task.id = item.task_id
		  AND task.id = ANY($2::uuid[])
		  AND task.status IN ('queued', 'running', 'cancel_requested')
		  AND item.status = 'queued'
		  AND item.attempts >= $1`, managementTaskMaxAttempts, lockedTaskIDs); err != nil {
		return domain.ManagementTask{}, postgresError("fail exhausted management task items", err)
	}
	if _, err := tx.Exec(ctx, `
		WITH summary AS (
			SELECT task.id AS task_id,
				count(item.id) AS total,
				count(item.id) FILTER (WHERE item.status = 'queued') AS queued,
				count(item.id) FILTER (WHERE item.status = 'running') AS running,
				count(item.id) FILTER (WHERE item.status = 'succeeded') AS succeeded,
				count(item.id) FILTER (WHERE item.status = 'failed') AS failed,
				count(item.id) FILTER (WHERE item.status = 'canceled') AS canceled
			FROM management_tasks task
			LEFT JOIN management_task_items item ON item.task_id = task.id
			WHERE task.id = ANY($1::uuid[])
			  AND task.status IN ('queued', 'running', 'cancel_requested')
			  AND (task.lease_until IS NULL OR task.lease_until <= now())
			GROUP BY task.id
		)
		UPDATE management_tasks task
		SET status = CASE
				WHEN summary.total = 0 THEN 'canceled'
				WHEN summary.canceled = summary.total THEN 'canceled'
				WHEN summary.failed = 0 AND summary.canceled = 0 THEN 'succeeded'
				WHEN summary.succeeded = 0 AND summary.failed > 0 AND summary.canceled = 0 THEN 'failed'
				ELSE 'partial'
			END,
			finished_at = now(), lease_owner = NULL, lease_until = NULL
		FROM summary
		WHERE task.status IN ('queued', 'running', 'cancel_requested')
		  AND summary.task_id = task.id
		  AND (task.lease_until IS NULL OR task.lease_until <= now())
		  AND summary.queued = 0 AND summary.running = 0`, lockedTaskIDs); err != nil {
		return domain.ManagementTask{}, postgresError("finish recovered management tasks", err)
	}
	var task domain.ManagementTask
	var startedAt pgtype.Timestamptz
	var leaseUntil time.Time
	err = tx.QueryRow(ctx, `
		WITH candidate AS (
			SELECT task.id
			FROM management_tasks task
			WHERE task.id = ANY($3::uuid[])
			  AND task.status IN ('queued', 'running')
			  AND (task.lease_until IS NULL OR task.lease_until <= now())
			  AND EXISTS (
				SELECT 1 FROM management_task_items item
				WHERE item.task_id = task.id AND item.status = 'queued'
			  )
			ORDER BY task.created_at, task.id
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE management_tasks task
		SET status = 'running', started_at = COALESCE(task.started_at, now()),
			lease_owner = $1, lease_until = now() + ($2 * interval '1 millisecond')
		FROM candidate
		WHERE task.id = candidate.id
		RETURNING task.id::text, task.actor, task.action, task.action_label,
			task.status, task.concurrency_limit, task.created_at, task.started_at,
			task.lease_until`, worker, lease.Milliseconds(), lockedTaskIDs).Scan(
		&task.ID, &task.Actor, &task.Action, &task.ActionLabel, &task.Status,
		&task.ConcurrencyLimit, &task.CreatedAt, &startedAt, &leaseUntil,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return domain.ManagementTask{}, postgresError("commit management task recovery", commitErr)
		}
		return domain.ManagementTask{}, ErrNotFound
	}
	if err != nil {
		return domain.ManagementTask{}, postgresError("claim management task", err)
	}
	if startedAt.Valid {
		value := startedAt.Time
		task.StartedAt = &value
	}
	task.LeaseOwner = worker
	task.LeaseUntil = &leaseUntil
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementTask{}, postgresError("commit management task claim", err)
	}
	return task, nil
}

func (p *Postgres) ClaimManagementTaskItems(ctx context.Context, id, worker string, limit int, lease time.Duration) ([]domain.ManagementTaskItem, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("claim management task items")
	}
	if limit < 1 || lease <= 0 {
		return nil, conflict("management task item lease")
	}
	taskID, err := lookupUUID(id)
	if err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, postgresError("begin management task item claim", err)
	}
	defer rollback(tx)
	var concurrencyLimit int
	var status, leaseOwner, action string
	var taskLease pgtype.Timestamptz
	err = tx.QueryRow(ctx, `
		SELECT concurrency_limit, status, COALESCE(lease_owner, ''), lease_until, action
		FROM management_tasks WHERE id = $1 FOR UPDATE`, taskID).Scan(
		&concurrencyLimit, &status, &leaseOwner, &taskLease, &action,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, postgresError("lock management task", err)
	}
	if status != domain.ManagementTaskRunning || leaseOwner != worker || !taskLease.Valid || !taskLease.Time.After(time.Now().UTC()) {
		return nil, ErrLeaseLost
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items
		SET status = 'canceled', finished_at = now(), error_code = NULL,
			lease_owner = NULL, lease_until = NULL
		WHERE task_id = $1 AND status = 'queued' AND resource_id IS NULL`, taskID); err != nil {
		return nil, postgresError("cancel deleted management task item", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items
		SET status = 'failed', lease_owner = NULL, lease_until = NULL,
			finished_at = now(), error_code = 'execution_outcome_unknown'
		WHERE task_id = $1 AND status = 'running' AND resource_id IS NULL
		  AND (lease_until IS NULL OR lease_until <= now())`, taskID); err != nil {
		return nil, postgresError("fail deleted running management task item", err)
	}
	if managementTaskReplaySafe(action) {
		if _, err := tx.Exec(ctx, `
			UPDATE management_task_items
			SET status = 'queued', lease_owner = NULL, lease_until = NULL,
				started_at = NULL, finished_at = NULL, error_code = NULL
			WHERE task_id = $1 AND status = 'running' AND resource_id IS NOT NULL
			  AND (lease_until IS NULL OR lease_until <= now())`, taskID); err != nil {
			return nil, postgresError("recover replay-safe management task item", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE management_task_items
			SET status = 'failed', lease_owner = NULL, lease_until = NULL,
				finished_at = now(), error_code = 'execution_outcome_unknown'
			WHERE task_id = $1 AND status = 'running' AND resource_id IS NOT NULL
			  AND (lease_until IS NULL OR lease_until <= now())`, taskID); err != nil {
			return nil, postgresError("fail non-replay-safe management task item", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items
		SET status = 'failed', finished_at = now(), error_code = 'retry_limit_exceeded',
			lease_owner = NULL, lease_until = NULL
		WHERE task_id = $1 AND status = 'queued' AND attempts >= $2`, taskID, managementTaskMaxAttempts); err != nil {
		return nil, postgresError("fail exhausted management task item", err)
	}
	summary := domain.ManagementTaskSummary{}
	if err := tx.QueryRow(ctx, `
		SELECT count(*)::int,
			count(*) FILTER (WHERE status = 'queued')::int,
			count(*) FILTER (WHERE status = 'running')::int,
			count(*) FILTER (WHERE status = 'succeeded')::int,
			count(*) FILTER (WHERE status = 'failed')::int,
			count(*) FILTER (WHERE status = 'canceled')::int
		FROM management_task_items WHERE task_id = $1`, taskID).Scan(
		&summary.Total, &summary.Queued, &summary.Running, &summary.Succeeded, &summary.Failed, &summary.Canceled,
	); err != nil {
		return nil, postgresError("summarize management task items", err)
	}
	if summary.Queued == 0 && summary.Running == 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE management_tasks
			SET status = $2, finished_at = now(), lease_owner = NULL, lease_until = NULL
			WHERE id = $1`, taskID, terminalManagementTaskStatus(summary)); err != nil {
			return nil, postgresError("finish recovered management task", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, postgresError("commit recovered management task", err)
		}
		return []domain.ManagementTaskItem{}, nil
	}
	limit = min(limit, concurrencyLimit-summary.Running)
	if limit <= 0 {
		if _, err := tx.Exec(ctx, `UPDATE management_tasks SET lease_until = now() + ($3 * interval '1 millisecond') WHERE id = $1 AND lease_owner = $2`, taskID, worker, lease.Milliseconds()); err != nil {
			return nil, postgresError("extend management task lease", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, postgresError("commit management task item claim", err)
		}
		return []domain.ManagementTaskItem{}, nil
	}
	rows, err := tx.Query(ctx, `
		WITH candidate AS (
			SELECT item.id
			FROM management_task_items item
			WHERE item.task_id = $1 AND item.status = 'queued' AND item.attempts < $5
			ORDER BY item.position
			LIMIT $3
			FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE management_task_items item
			SET status = 'running', attempts = attempts + 1,
				started_at = now(), finished_at = NULL, error_code = NULL,
				lease_owner = $2, lease_until = now() + ($4 * interval '1 millisecond')
			FROM candidate
			WHERE item.id = candidate.id
			RETURNING item.*
		)
		SELECT claimed.id::text, claimed.task_id::text, claimed.resource_snapshot_id::text,
			claimed.resource_name, claimed.instance_snapshot_id::text, claimed.instance_name, claimed.platform,
			claimed.resource_kind, claimed.position, claimed.status, claimed.attempts,
			claimed.started_at, claimed.finished_at, COALESCE(claimed.error_code, '')
		FROM claimed
		ORDER BY claimed.position`, taskID, worker, limit, lease.Milliseconds(), managementTaskMaxAttempts)
	if err != nil {
		return nil, postgresError("claim management task items", err)
	}
	items := make([]domain.ManagementTaskItem, 0, limit)
	for rows.Next() {
		item, scanErr := scanManagementTaskItem(rows)
		if scanErr != nil {
			rows.Close()
			return nil, postgresError("scan claimed management task item", scanErr)
		}
		item.LeaseOwner = worker
		leaseUntil := time.Now().UTC().Add(lease)
		item.LeaseUntil = &leaseUntil
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, postgresError("claim management task items", err)
	}
	rows.Close()
	if _, err := tx.Exec(ctx, `UPDATE management_tasks SET lease_until = now() + ($3 * interval '1 millisecond') WHERE id = $1 AND lease_owner = $2`, taskID, worker, lease.Milliseconds()); err != nil {
		return nil, postgresError("extend management task lease", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, postgresError("commit management task item claim", err)
	}
	return items, nil
}

func (p *Postgres) CompleteManagementTaskItem(ctx context.Context, completion domain.ManagementTaskItemCompletion) error {
	if p == nil || p.pool == nil {
		return unavailable("complete management task item")
	}
	if err := prepareManagementTaskCompletion(&completion); err != nil {
		return err
	}
	itemID, err := lookupUUID(completion.ItemID)
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return postgresError("begin management task item completion", err)
	}
	defer rollback(tx)
	var taskID pgtype.UUID
	err = tx.QueryRow(ctx, `
		SELECT item.task_id
		FROM management_task_items item
		JOIN management_tasks task ON task.id = item.task_id
		WHERE item.id = $1
		FOR UPDATE OF task`, itemID).Scan(&taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLeaseLost
	}
	if err != nil {
		return postgresError("lock management task item completion", err)
	}
	result, err := tx.Exec(ctx, `
		UPDATE management_task_items
		SET status = $3, finished_at = $4, error_code = NULLIF($5, ''),
			lease_owner = NULL, lease_until = NULL
		WHERE id = $1 AND status = 'running' AND lease_owner = $2`,
		itemID, completion.Worker, completion.Status, completion.FinishedAt, completion.ErrorCode)
	if err != nil {
		return postgresError("complete management task item", err)
	}
	if result.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	var summary domain.ManagementTaskSummary
	if err := tx.QueryRow(ctx, `
		SELECT count(*)::int,
			count(*) FILTER (WHERE status = 'queued')::int,
			count(*) FILTER (WHERE status = 'running')::int,
			count(*) FILTER (WHERE status = 'succeeded')::int,
			count(*) FILTER (WHERE status = 'failed')::int,
			count(*) FILTER (WHERE status = 'canceled')::int
		FROM management_task_items WHERE task_id = $1`, taskID).Scan(
		&summary.Total, &summary.Queued, &summary.Running, &summary.Succeeded, &summary.Failed, &summary.Canceled,
	); err != nil {
		return postgresError("summarize management task", err)
	}
	if summary.Queued == 0 && summary.Running == 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE management_tasks
			SET status = $2, finished_at = $3, lease_owner = NULL, lease_until = NULL
			WHERE id = $1 AND status <> 'canceled'`, taskID, terminalManagementTaskStatus(summary), completion.FinishedAt); err != nil {
			return postgresError("finish management task", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit management task item completion", err)
	}
	return nil
}

func (p *Postgres) RetryManagementTask(ctx context.Context, id string, now time.Time) (domain.ManagementTask, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementTask{}, unavailable("retry management task")
	}
	taskID, err := lookupUUID(id)
	if err != nil {
		return domain.ManagementTask{}, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.ManagementTask{}, postgresError("begin management task retry", err)
	}
	defer rollback(tx)
	var taskStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM management_tasks WHERE id = $1 FOR UPDATE`, taskID).Scan(&taskStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ManagementTask{}, ErrNotFound
	}
	if err != nil {
		return domain.ManagementTask{}, postgresError("lock management task retry", err)
	}
	if taskStatus != domain.ManagementTaskFailed && taskStatus != domain.ManagementTaskPartial {
		return domain.ManagementTask{}, conflict("management task is not retryable")
	}
	tag, err := tx.Exec(ctx, `
		UPDATE management_task_items
		SET status = 'queued', started_at = NULL, finished_at = NULL,
			error_code = NULL, lease_owner = NULL, lease_until = NULL
		WHERE task_id = $1 AND status = 'failed' AND attempts < $2`, taskID, managementTaskMaxAttempts)
	if err != nil {
		return domain.ManagementTask{}, postgresError("retry management task items", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ManagementTask{}, conflict("management task has no failed items")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_tasks
		SET status = 'queued', finished_at = NULL, lease_owner = NULL, lease_until = NULL
		WHERE id = $1`, taskID); err != nil {
		return domain.ManagementTask{}, postgresError("retry management task", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementTask{}, postgresError("commit management task retry", err)
	}
	return p.GetManagementTask(ctx, id)
}

func (p *Postgres) CancelManagementTask(ctx context.Context, id string, now time.Time) (domain.ManagementTask, error) {
	if p == nil || p.pool == nil {
		return domain.ManagementTask{}, unavailable("cancel management task")
	}
	taskID, err := lookupUUID(id)
	if err != nil {
		return domain.ManagementTask{}, err
	}
	now = nonZeroTime(now).UTC()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.ManagementTask{}, postgresError("begin management task cancel", err)
	}
	defer rollback(tx)
	var taskStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM management_tasks WHERE id = $1 FOR UPDATE`, taskID).Scan(&taskStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ManagementTask{}, ErrNotFound
	}
	if err != nil {
		return domain.ManagementTask{}, postgresError("lock management task cancel", err)
	}
	if taskStatus != domain.ManagementTaskQueued && taskStatus != domain.ManagementTaskRunning && taskStatus != domain.ManagementTaskCancelRequested {
		return domain.ManagementTask{}, conflict("management task is already finished")
	}
	if _, err := tx.Exec(ctx, `
		UPDATE management_task_items
		SET status = 'canceled', finished_at = $2, error_code = NULL,
			lease_owner = NULL, lease_until = NULL
		WHERE task_id = $1 AND status = 'queued'`, taskID, now); err != nil {
		return domain.ManagementTask{}, postgresError("cancel management task items", err)
	}
	var summary domain.ManagementTaskSummary
	if err := tx.QueryRow(ctx, `
		SELECT count(*)::int,
			count(*) FILTER (WHERE status = 'queued')::int,
			count(*) FILTER (WHERE status = 'running')::int,
			count(*) FILTER (WHERE status = 'succeeded')::int,
			count(*) FILTER (WHERE status = 'failed')::int,
			count(*) FILTER (WHERE status = 'canceled')::int
		FROM management_task_items WHERE task_id = $1`, taskID).Scan(
		&summary.Total, &summary.Queued, &summary.Running, &summary.Succeeded, &summary.Failed, &summary.Canceled,
	); err != nil {
		return domain.ManagementTask{}, postgresError("summarize canceled management task", err)
	}
	if summary.Running > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE management_tasks
			SET status = 'cancel_requested', finished_at = NULL
			WHERE id = $1`, taskID); err != nil {
			return domain.ManagementTask{}, postgresError("request management task cancellation", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `
			UPDATE management_tasks
			SET status = $2, finished_at = $3, lease_owner = NULL, lease_until = NULL
			WHERE id = $1`, taskID, terminalManagementTaskStatus(summary), now); err != nil {
			return domain.ManagementTask{}, postgresError("finish canceled management task", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.ManagementTask{}, postgresError("commit management task cancel", err)
	}
	return p.GetManagementTask(ctx, id)
}

func scanManagementTask(row rowScanner) (domain.ManagementTask, error) {
	var task domain.ManagementTask
	var startedAt, finishedAt pgtype.Timestamptz
	err := row.Scan(
		&task.ID, &task.Actor, &task.Action, &task.ActionLabel, &task.Status,
		&task.ConcurrencyLimit, &task.CreatedAt, &startedAt, &finishedAt,
		&task.Summary.Total, &task.Summary.Queued, &task.Summary.Running,
		&task.Summary.Succeeded, &task.Summary.Failed, &task.Summary.Canceled,
	)
	if err != nil {
		return domain.ManagementTask{}, err
	}
	if startedAt.Valid {
		value := startedAt.Time
		task.StartedAt = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		task.FinishedAt = &value
	}
	return task, nil
}

func scanManagementTaskItem(row rowScanner) (domain.ManagementTaskItem, error) {
	var item domain.ManagementTaskItem
	var startedAt, finishedAt pgtype.Timestamptz
	err := row.Scan(
		&item.ID, &item.TaskID, &item.ResourceID, &item.ResourceName,
		&item.InstanceID, &item.InstanceName, &item.Platform, &item.ResourceKind,
		&item.Position, &item.Status, &item.Attempts, &startedAt, &finishedAt, &item.ErrorCode,
	)
	if err != nil {
		return domain.ManagementTaskItem{}, err
	}
	if startedAt.Valid {
		value := startedAt.Time
		item.StartedAt = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		item.FinishedAt = &value
	}
	return item, nil
}
