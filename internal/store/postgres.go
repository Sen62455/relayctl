package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const instanceColumns = `
	i.id::text,
	i.kind,
	i.measurement_layer,
	i.name,
	i.base_url,
	i.enabled,
	i.verify_tls,
	i.timeout_ms,
	i.collection_interval_seconds,
	i.status,
	COALESCE(i.latency_ms, 0)::bigint,
	COALESCE(i.version, ''),
	i.last_seen_at,
	COALESCE(i.last_error_text, ''),
	COALESCE((
		SELECT array_agg(ic.capability ORDER BY ic.capability)
		FROM instance_capabilities ic
		WHERE ic.instance_id = i.id
		  AND ic.state = 'supported'
	), '{}'::text[]),
	EXISTS (
		SELECT 1
		FROM instance_credentials credential
		WHERE credential.instance_id = i.id
	),
	i.config_revision,
	i.created_at,
	i.updated_at`

type Postgres struct {
	pool *pgxpool.Pool
}

var _ Store = (*Postgres)(nil)

func NewPostgres(pool *pgxpool.Pool) *Postgres {
	return &Postgres{pool: pool}
}

func (p *Postgres) Name() string { return "postgres" }

func (p *Postgres) Ping(ctx context.Context) error {
	if p == nil || p.pool == nil {
		return unavailable("ping")
	}
	if err := p.pool.Ping(ctx); err != nil {
		return postgresError("ping", err)
	}
	return nil
}

func (p *Postgres) ListInstances(ctx context.Context) ([]domain.Instance, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list instances")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT `+instanceColumns+`
		FROM instances i
		ORDER BY
			CASE i.status
				WHEN 'down' THEN 0
				WHEN 'degraded' THEN 1
				WHEN 'unknown' THEN 2
				WHEN 'healthy' THEN 3
				ELSE 4
			END,
			i.name`)
	if err != nil {
		return nil, postgresError("list instances", err)
	}
	defer rows.Close()

	instances := make([]domain.Instance, 0)
	for rows.Next() {
		instance, scanErr := scanInstance(rows)
		if scanErr != nil {
			return nil, postgresError("scan instance", scanErr)
		}
		instances = append(instances, instance)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list instances", err)
	}
	return instances, nil
}

func (p *Postgres) GetInstance(ctx context.Context, id string) (domain.Instance, error) {
	if p == nil || p.pool == nil {
		return domain.Instance{}, unavailable("get instance")
	}
	instanceID, err := lookupUUID(id)
	if err != nil {
		return domain.Instance{}, err
	}
	return getInstance(ctx, p.pool, instanceID)
}

func (p *Postgres) CreateInstance(ctx context.Context, instance domain.Instance, credential *domain.EncryptedCredential) (domain.Instance, error) {
	if p == nil || p.pool == nil {
		return domain.Instance{}, unavailable("create instance")
	}
	instanceID, err := createUUID(instance.ID)
	if err != nil {
		return domain.Instance{}, err
	}
	prepareNewInstance(&instance)

	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Instance{}, postgresError("create instance", err)
	}
	defer rollback(tx)

	_, err = tx.Exec(ctx, `
		INSERT INTO instances (
			id, kind, measurement_layer, name, base_url, enabled, verify_tls,
			timeout_ms, collection_interval_seconds, status, latency_ms,
			version, last_seen_at, last_error_text, config_revision,
			created_at, updated_at
		)
		VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			NULLIF($12, ''), $13, NULLIF($14, ''), $15,
			$16, $17
		)`,
		instanceID,
		instance.Kind,
		instance.MeasurementLayer,
		instance.Name,
		instance.BaseURL,
		instance.Enabled,
		instance.VerifyTLS,
		instance.TimeoutMS,
		instance.CollectionIntervalS,
		instance.Status,
		instance.LatencyMS,
		instance.Version,
		instance.LastSeenAt,
		instance.LastError,
		instance.ConfigRevision,
		instance.CreatedAt,
		instance.UpdatedAt,
	)
	if err != nil {
		return domain.Instance{}, postgresError("create instance", err)
	}

	if credential != nil {
		if err := insertCredential(ctx, tx, instanceID, *credential, instance.CreatedAt); err != nil {
			return domain.Instance{}, err
		}
	}
	if err := replaceCapabilities(ctx, tx, instanceID, domain.ProbeResult{
		Capabilities: instance.Capabilities, CheckedAt: instance.UpdatedAt,
	}); err != nil {
		return domain.Instance{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO collector_states (instance_id, stream, next_run_at)
		SELECT $1, stream, $2
		FROM unnest($3::text[]) AS streams(stream)`,
		instanceID,
		instance.CreatedAt,
		domain.CollectionStreamsFor(instance.Kind),
	); err != nil {
		return domain.Instance{}, postgresError("create collector state", err)
	}

	created, err := getInstance(ctx, tx, instanceID)
	if err != nil {
		return domain.Instance{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Instance{}, postgresError("commit instance creation", err)
	}
	return created, nil
}

func (p *Postgres) UpdateInstanceConfig(ctx context.Context, instance domain.Instance) (domain.Instance, error) {
	if p == nil || p.pool == nil {
		return domain.Instance{}, unavailable("update instance")
	}
	instanceID, err := lookupUUID(instance.ID)
	if err != nil {
		return domain.Instance{}, err
	}
	updatedAt := nonZeroTime(instance.UpdatedAt)

	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Instance{}, postgresError("update instance", err)
	}
	defer rollback(tx)

	tag, err := tx.Exec(ctx, `
		UPDATE instances
		SET name = $2,
			base_url = $3,
			enabled = $4,
			verify_tls = $5,
			timeout_ms = $6,
			collection_interval_seconds = $7,
			status = CASE
				WHEN base_url IS DISTINCT FROM $3
				  OR verify_tls IS DISTINCT FROM $5
				THEN 'unknown'
				ELSE status
			END,
			last_error_code = CASE
				WHEN base_url IS DISTINCT FROM $3
				  OR verify_tls IS DISTINCT FROM $5
				THEN NULL
				ELSE last_error_code
			END,
			last_error_text = CASE
				WHEN base_url IS DISTINCT FROM $3
				  OR verify_tls IS DISTINCT FROM $5
				THEN NULL
				ELSE last_error_text
			END,
			config_revision = config_revision + 1,
			updated_at = $8
		WHERE id = $1
		  AND config_revision = $9`,
		instanceID,
		instance.Name,
		instance.BaseURL,
		instance.Enabled,
		instance.VerifyTLS,
		instance.TimeoutMS,
		instance.CollectionIntervalS,
		updatedAt,
		instance.ConfigRevision,
	)
	if err != nil {
		return domain.Instance{}, postgresError("update instance", err)
	}
	if tag.RowsAffected() == 0 {
		exists, existsErr := instanceExists(ctx, tx, instanceID)
		if existsErr != nil {
			return domain.Instance{}, existsErr
		}
		if !exists {
			return domain.Instance{}, notFound("update instance")
		}
		return domain.Instance{}, conflict("update instance")
	}

	if err := scheduleCollectorsNow(ctx, tx, instanceID, updatedAt); err != nil {
		return domain.Instance{}, err
	}
	updated, err := getInstance(ctx, tx, instanceID)
	if err != nil {
		return domain.Instance{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Instance{}, postgresError("commit instance update", err)
	}
	return updated, nil
}

func (p *Postgres) DeleteInstance(ctx context.Context, id string) error {
	if p == nil || p.pool == nil {
		return unavailable("delete instance")
	}
	instanceID, err := lookupUUID(id)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM instances WHERE id = $1`, instanceID)
	if err != nil {
		return postgresError("delete instance", err)
	}
	if tag.RowsAffected() == 0 {
		return notFound("delete instance")
	}
	return nil
}

func (p *Postgres) SetCredential(ctx context.Context, id string, value domain.EncryptedCredential, updatedAt time.Time) (domain.Instance, error) {
	if p == nil || p.pool == nil {
		return domain.Instance{}, unavailable("set credential")
	}
	instanceID, err := lookupUUID(id)
	if err != nil {
		return domain.Instance{}, err
	}
	updatedAt = nonZeroTime(updatedAt)

	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return domain.Instance{}, postgresError("set credential", err)
	}
	defer rollback(tx)

	tag, err := tx.Exec(ctx, `
		UPDATE instances
		SET config_revision = config_revision + 1,
			status = 'unknown',
			last_error_code = NULL,
			last_error_text = NULL,
			updated_at = $2
		WHERE id = $1`, instanceID, updatedAt)
	if err != nil {
		return domain.Instance{}, postgresError("set credential", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.Instance{}, notFound("set credential")
	}

	if err := upsertCredential(ctx, tx, instanceID, value, updatedAt); err != nil {
		return domain.Instance{}, err
	}
	if err := scheduleCollectorsNow(ctx, tx, instanceID, updatedAt); err != nil {
		return domain.Instance{}, err
	}
	updated, err := getInstance(ctx, tx, instanceID)
	if err != nil {
		return domain.Instance{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Instance{}, postgresError("commit credential update", err)
	}
	return updated, nil
}

func (p *Postgres) GetCredential(ctx context.Context, id string) (domain.EncryptedCredential, error) {
	if p == nil || p.pool == nil {
		return domain.EncryptedCredential{}, unavailable("get credential")
	}
	instanceID, err := lookupUUID(id)
	if err != nil {
		return domain.EncryptedCredential{}, err
	}
	var credential domain.EncryptedCredential
	err = p.pool.QueryRow(ctx, `
		SELECT ciphertext, data_nonce, wrapped_dek, wrap_nonce, key_version
		FROM instance_credentials
		WHERE instance_id = $1`, instanceID).Scan(
		&credential.Ciphertext,
		&credential.DataNonce,
		&credential.WrappedKey,
		&credential.WrapNonce,
		&credential.KeyVersion,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.EncryptedCredential{}, notFound("get credential")
	}
	if err != nil {
		return domain.EncryptedCredential{}, postgresError("get credential", err)
	}
	return credential, nil
}

func (p *Postgres) SaveProbeResult(ctx context.Context, record domain.ProbeRecord) (bool, error) {
	if p == nil || p.pool == nil {
		return false, unavailable("save probe")
	}
	instanceID, err := lookupUUID(record.InstanceID)
	if err != nil {
		return false, err
	}
	record.Stream = healthStream(record.Stream)
	record.StartedAt = nonZeroTime(record.StartedAt)
	record.Probe.CheckedAt = probeTime(record.Probe.CheckedAt, record.StartedAt)

	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, postgresError("save probe", err)
	}
	defer rollback(tx)

	tag, err := updateSnapshot(ctx, tx, instanceID, record.ExpectedConfigRevision, record.Probe)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		exists, existsErr := instanceExists(ctx, tx, instanceID)
		if existsErr != nil {
			return false, existsErr
		}
		if !exists {
			return false, notFound("save probe")
		}
		return false, nil
	}

	runID, err := insertCollectionRun(ctx, tx, collectionRun{
		InstanceID:  instanceID,
		Stream:      record.Stream,
		Status:      "succeeded",
		StartedAt:   record.StartedAt,
		FinishedAt:  record.Probe.CheckedAt,
		RowsWritten: 1,
	})
	if err != nil {
		return false, err
	}
	if err := insertHealthObservation(ctx, tx, instanceID, runID, record.Probe); err != nil {
		return false, err
	}
	if err := replaceCapabilities(ctx, tx, instanceID, record.Probe); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, postgresError("commit probe", err)
	}
	return true, nil
}

func (p *Postgres) ClaimHealthChecks(ctx context.Context, worker string, limit int, lease time.Duration) ([]domain.HealthCheckJob, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("claim health checks")
	}
	if limit <= 0 {
		return []domain.HealthCheckJob{}, nil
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
		RETURNING cs.instance_id::text, cs.stream, due.config_revision, cs.lease_owner, cs.lease_until`, worker, limit, leaseSeconds)
	if err != nil {
		return nil, postgresError("claim health checks", err)
	}
	defer rows.Close()

	jobs := make([]domain.HealthCheckJob, 0, limit)
	for rows.Next() {
		var job domain.HealthCheckJob
		var leaseUntil pgtype.Timestamptz
		if err := rows.Scan(&job.InstanceID, &job.Stream, &job.ExpectedConfigRevision, &job.LeaseOwner, &leaseUntil); err != nil {
			return nil, postgresError("scan health check", err)
		}
		if !leaseUntil.Valid {
			return nil, unavailable("scan health check lease")
		}
		job.LeaseUntil = leaseUntil.Time
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("claim health checks", err)
	}
	return jobs, nil
}

func (p *Postgres) ReleaseHealthChecks(ctx context.Context, jobs []domain.HealthCheckJob) error {
	if p == nil || p.pool == nil {
		return unavailable("release health checks")
	}
	if len(jobs) == 0 {
		return nil
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("release health checks", err)
	}
	defer rollback(tx)
	for _, job := range jobs {
		instanceID, err := lookupUUID(job.InstanceID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collector_states
			SET lease_owner = NULL,
				lease_until = NULL,
				next_run_at = now()
			WHERE instance_id = $1
			  AND stream = $2
			  AND lease_owner = $3`, instanceID, healthStream(job.Stream), job.LeaseOwner); err != nil {
			return postgresError("release health check", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit released health checks", err)
	}
	return nil
}

func (p *Postgres) CompleteHealthCheck(ctx context.Context, completion domain.HealthCheckCompletion) error {
	if p == nil || p.pool == nil {
		return unavailable("complete health check")
	}
	instanceID, err := lookupUUID(completion.Job.InstanceID)
	if err != nil {
		return err
	}
	completion.Job.Stream = healthStream(completion.Job.Stream)
	completion.FinishedAt = nonZeroTime(completion.FinishedAt)
	completion.StartedAt = probeTime(completion.StartedAt, completion.FinishedAt)
	completion.Probe.CheckedAt = probeTime(completion.Probe.CheckedAt, completion.FinishedAt)

	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return postgresError("complete health check", err)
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
		return notFound("complete health check")
	}
	if err != nil {
		return postgresError("lock instance", err)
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
		return leaseLost("complete health check")
	}
	if err != nil {
		return postgresError("lock collector state", err)
	}
	if !leaseOwner.Valid || leaseOwner.String != completion.Worker || !leaseActive {
		return leaseLost("complete health check")
	}
	if completion.Canceled {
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
			return postgresError("cancel health check", err)
		}
		if tag.RowsAffected() == 0 {
			return leaseLost("complete health check")
		}
		if err := tx.Commit(ctx); err != nil {
			return postgresError("commit canceled health check", err)
		}
		return nil
	}

	if currentRevision != completion.Job.ExpectedConfigRevision {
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
			return postgresError("release stale health check", err)
		}
		if tag.RowsAffected() == 0 {
			return leaseLost("complete health check")
		}
		if err := tx.Commit(ctx); err != nil {
			return postgresError("commit stale health check", err)
		}
		return nil
	}

	if completion.CollectorError != "" {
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
		failureCount++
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
			return postgresError("fail health check", err)
		}
		if tag.RowsAffected() == 0 {
			return leaseLost("complete health check")
		}
		if err := tx.Commit(ctx); err != nil {
			return postgresError("commit failed health check", err)
		}
		return nil
	}

	tag, err := updateSnapshot(ctx, tx, instanceID, completion.Job.ExpectedConfigRevision, completion.Probe)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("complete health check")
	}
	runID, err := insertCollectionRun(ctx, tx, collectionRun{
		InstanceID:  instanceID,
		Stream:      completion.Job.Stream,
		Status:      "succeeded",
		StartedAt:   completion.StartedAt,
		FinishedAt:  completion.FinishedAt,
		RowsWritten: 1,
	})
	if err != nil {
		return err
	}
	if err := insertHealthObservation(ctx, tx, instanceID, runID, completion.Probe); err != nil {
		return err
	}
	if err := replaceCapabilities(ctx, tx, instanceID, completion.Probe); err != nil {
		return err
	}
	nextRun := completion.FinishedAt.Add(time.Duration(intervalSeconds) * time.Second)
	tag, err = tx.Exec(ctx, `
		UPDATE collector_states
		SET lease_owner = NULL,
			lease_until = NULL,
			next_run_at = $4,
			last_success_at = $5,
			failure_count = 0,
			last_error_code = NULL,
			last_error_text = NULL,
			credential_revision = $6
		WHERE instance_id = $1
		  AND stream = $2
		  AND lease_owner = $3
		  AND lease_until > now()`,
		instanceID,
		completion.Job.Stream,
		completion.Worker,
		nextRun,
		completion.FinishedAt,
		currentRevision,
	)
	if err != nil {
		return postgresError("finish health check", err)
	}
	if tag.RowsAffected() == 0 {
		return leaseLost("complete health check")
	}
	if err := tx.Commit(ctx); err != nil {
		return postgresError("commit health check", err)
	}
	return nil
}

type rowScanner interface {
	Scan(...any) error
}

type postgresQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func scanInstance(row rowScanner) (domain.Instance, error) {
	var instance domain.Instance
	var kind string
	var layer string
	var status string
	var lastSeen pgtype.Timestamptz
	err := row.Scan(
		&instance.ID,
		&kind,
		&layer,
		&instance.Name,
		&instance.BaseURL,
		&instance.Enabled,
		&instance.VerifyTLS,
		&instance.TimeoutMS,
		&instance.CollectionIntervalS,
		&status,
		&instance.LatencyMS,
		&instance.Version,
		&lastSeen,
		&instance.LastError,
		&instance.Capabilities,
		&instance.CredentialConfigured,
		&instance.ConfigRevision,
		&instance.CreatedAt,
		&instance.UpdatedAt,
	)
	if err != nil {
		return domain.Instance{}, err
	}
	instance.Kind = domain.PlatformKind(kind)
	instance.MeasurementLayer = domain.MeasurementLayer(layer)
	instance.Status = domain.HealthStatus(status)
	if lastSeen.Valid {
		seenAt := lastSeen.Time
		instance.LastSeenAt = &seenAt
	}
	if instance.Capabilities == nil {
		instance.Capabilities = []string{}
	}
	return instance, nil
}

func getInstance(ctx context.Context, db postgresQuerier, id pgtype.UUID) (domain.Instance, error) {
	instance, err := scanInstance(db.QueryRow(ctx, `
		SELECT `+instanceColumns+`
		FROM instances i
		WHERE i.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Instance{}, notFound("get instance")
	}
	if err != nil {
		return domain.Instance{}, postgresError("get instance", err)
	}
	return instance, nil
}

func prepareNewInstance(instance *domain.Instance) {
	now := time.Now().UTC()
	if instance.MeasurementLayer == "" {
		instance.MeasurementLayer = domain.MeasurementLayerFor(instance.Kind)
	}
	if instance.Status == "" {
		instance.Status = domain.HealthUnknown
	}
	if instance.ConfigRevision < 1 {
		instance.ConfigRevision = 1
	}
	if instance.CreatedAt.IsZero() {
		instance.CreatedAt = now
	}
	if instance.UpdatedAt.IsZero() {
		instance.UpdatedAt = instance.CreatedAt
	}
	if instance.Capabilities == nil {
		instance.Capabilities = []string{}
	}
}

func insertCredential(ctx context.Context, tx pgx.Tx, id pgtype.UUID, value domain.EncryptedCredential, createdAt time.Time) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO instance_credentials (
			instance_id, ciphertext, data_nonce, wrapped_dek, wrap_nonce,
			key_version, created_at, rotated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
		id,
		value.Ciphertext,
		value.DataNonce,
		value.WrappedKey,
		value.WrapNonce,
		value.KeyVersion,
		createdAt,
	)
	if err != nil {
		return postgresError("insert credential", err)
	}
	return nil
}

func upsertCredential(ctx context.Context, tx pgx.Tx, id pgtype.UUID, value domain.EncryptedCredential, updatedAt time.Time) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO instance_credentials (
			instance_id, ciphertext, data_nonce, wrapped_dek, wrap_nonce,
			key_version, created_at, rotated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (instance_id) DO UPDATE
		SET ciphertext = EXCLUDED.ciphertext,
			data_nonce = EXCLUDED.data_nonce,
			wrapped_dek = EXCLUDED.wrapped_dek,
			wrap_nonce = EXCLUDED.wrap_nonce,
			key_version = EXCLUDED.key_version,
			rotated_at = EXCLUDED.rotated_at`,
		id,
		value.Ciphertext,
		value.DataNonce,
		value.WrappedKey,
		value.WrapNonce,
		value.KeyVersion,
		updatedAt,
	)
	if err != nil {
		return postgresError("upsert credential", err)
	}
	return nil
}

func scheduleCollectorsNow(ctx context.Context, tx pgx.Tx, id pgtype.UUID, nextRun time.Time) error {
	tag, err := tx.Exec(ctx, `
		UPDATE collector_states
		SET next_run_at = $2
		WHERE instance_id = $1`, id, nextRun)
	if err != nil {
		return postgresError("schedule collectors", err)
	}
	if tag.RowsAffected() == 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO collector_states (instance_id, stream, next_run_at)
			VALUES ($1, 'health', $2)
			ON CONFLICT (instance_id, stream) DO UPDATE
			SET next_run_at = EXCLUDED.next_run_at`, id, nextRun); err != nil {
			return postgresError("schedule collectors", err)
		}
	}
	return nil
}

func replaceCapabilities(ctx context.Context, tx pgx.Tx, id pgtype.UUID, probe domain.ProbeResult) error {
	capabilities := domain.ProbeCapabilityRecords(probe)
	if len(capabilities) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM instance_capabilities
		WHERE instance_id = $1`, id); err != nil {
		return postgresError("replace capabilities", err)
	}
	for _, capability := range capabilities {
		details, err := json.Marshal(capability)
		if err != nil {
			return unavailable("encode capability details")
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO instance_capabilities (instance_id, capability, state, details, probed_at)
			VALUES ($1, $2, $3, $4::jsonb, $5)`, id, capability.ID, capability.State, details, capability.ProbedAt); err != nil {
			return postgresError("replace capabilities", err)
		}
	}
	return nil
}

func (p *Postgres) ListInstanceCapabilities(ctx context.Context, instanceID string) ([]domain.InstanceCapability, error) {
	if p == nil || p.pool == nil {
		return nil, unavailable("list instance capabilities")
	}
	var id any
	if instanceID != "" {
		value, err := lookupUUID(instanceID)
		if err != nil {
			return nil, err
		}
		id = value
		var exists bool
		if err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM instances WHERE id = $1)`, value).Scan(&exists); err != nil {
			return nil, postgresError("check capability instance", err)
		}
		if !exists {
			return nil, notFound("list instance capabilities")
		}
	}
	rows, err := p.pool.Query(ctx, `
		SELECT instance_id::text, capability, state, details, probed_at
		FROM instance_capabilities
		WHERE ($1::uuid IS NULL OR instance_id = $1)
		ORDER BY instance_id, capability`, id)
	if err != nil {
		return nil, postgresError("list instance capabilities", err)
	}
	defer rows.Close()
	result := make([]domain.InstanceCapability, 0)
	for rows.Next() {
		var capability domain.InstanceCapability
		var details []byte
		var state string
		var probedAt time.Time
		if err := rows.Scan(&capability.InstanceID, &capability.ID, &state, &details, &probedAt); err != nil {
			return nil, postgresError("scan instance capability", err)
		}
		instanceID := capability.InstanceID
		capabilityID := capability.ID
		if len(details) > 0 {
			if err := json.Unmarshal(details, &capability); err != nil {
				return nil, unavailable("decode capability details")
			}
		}
		capability.InstanceID = instanceID
		capability.ID = capabilityID
		capability.State = state
		capability.ProbedAt = probedAt
		if capability.Label == "" {
			capability.Label = capability.ID
		}
		result = append(result, capability)
	}
	if err := rows.Err(); err != nil {
		return nil, postgresError("list instance capabilities", err)
	}
	return result, nil
}

func updateSnapshot(ctx context.Context, tx pgx.Tx, id pgtype.UUID, expectedRevision int64, probe domain.ProbeResult) (pgconn.CommandTag, error) {
	lastError := any(nil)
	if probe.Status != domain.HealthHealthy && probe.Message != "" {
		lastError = probe.Message
	}
	tag, err := tx.Exec(ctx, `
		UPDATE instances
		SET status = $3,
			latency_ms = $4,
			version = NULLIF($5, ''),
			last_seen_at = $6,
			last_error_code = NULL,
			last_error_text = $7,
			updated_at = $6
		WHERE id = $1
		  AND config_revision = $2`,
		id,
		expectedRevision,
		probe.Status,
		probe.LatencyMS,
		probe.Version,
		probe.CheckedAt,
		lastError,
	)
	if err != nil {
		return pgconn.CommandTag{}, postgresError("update probe snapshot", err)
	}
	return tag, nil
}

type collectionRun struct {
	InstanceID  pgtype.UUID
	Stream      string
	Status      string
	StartedAt   time.Time
	FinishedAt  time.Time
	RowsWritten int
	ErrorCode   string
	ErrorText   string
}

func insertCollectionRun(ctx context.Context, tx pgx.Tx, run collectionRun) (pgtype.UUID, error) {
	var id pgtype.UUID
	err := tx.QueryRow(ctx, `
		INSERT INTO collection_runs (
			instance_id, stream, status, started_at, finished_at,
			rows_written, error_code, error_text
		)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''))
		RETURNING id`,
		run.InstanceID,
		run.Stream,
		run.Status,
		run.StartedAt,
		run.FinishedAt,
		run.RowsWritten,
		run.ErrorCode,
		run.ErrorText,
	).Scan(&id)
	if err != nil {
		return pgtype.UUID{}, postgresError("insert collection run", err)
	}
	return id, nil
}

func insertHealthObservation(ctx context.Context, tx pgx.Tx, instanceID, runID pgtype.UUID, probe domain.ProbeResult) error {
	var reachable any
	switch probe.Status {
	case domain.HealthHealthy, domain.HealthDegraded:
		reachable = true
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO health_observations (
			instance_id, observed_at, status, reachable, latency_ms,
			version, details, collection_run_id
		)
		VALUES (
			$1, $2, $3, $4, $5,
			NULLIF($6, ''), jsonb_build_object('message', $7::text), $8
		)`,
		instanceID,
		probe.CheckedAt,
		probe.Status,
		reachable,
		probe.LatencyMS,
		probe.Version,
		probe.Message,
		runID,
	)
	if err != nil {
		return postgresError("insert health observation", err)
	}
	return nil
}

func instanceExists(ctx context.Context, tx pgx.Tx, id pgtype.UUID) (bool, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM instances WHERE id = $1)`, id).Scan(&exists); err != nil {
		return false, postgresError("check instance", err)
	}
	return exists, nil
}

func collectorBackoff(failureCount int) time.Duration {
	if failureCount < 1 {
		failureCount = 1
	}
	exponent := failureCount - 1
	if exponent > 6 {
		exponent = 6
	}
	backoff := time.Minute * time.Duration(1<<exponent)
	if backoff > time.Hour {
		return time.Hour
	}
	return backoff
}

func durationSeconds(value time.Duration) int64 {
	if value <= 0 {
		return 1
	}
	seconds := int64(value / time.Second)
	if value%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		return 1
	}
	return seconds
}

func healthStream(stream string) string {
	if stream == "" {
		return "health"
	}
	return stream
}

func nonZeroTime(value time.Time) time.Time {
	if value.IsZero() {
		return time.Now().UTC()
	}
	return value
}

func probeTime(value, fallback time.Time) time.Time {
	if value.IsZero() {
		return fallback
	}
	return value
}

func lookupUUID(value string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil || !id.Valid {
		return pgtype.UUID{}, notFound("instance")
	}
	return id, nil
}

func createUUID(value string) (pgtype.UUID, error) {
	var id pgtype.UUID
	if err := id.Scan(value); err != nil || !id.Valid {
		return pgtype.UUID{}, conflict("create instance")
	}
	return id, nil
}

func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

func postgresError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound(operation)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23502", "23503", "23505", "23514", "22P02":
			return conflict(operation)
		}
	}
	return unavailable(operation)
}

func notFound(operation string) error {
	return fmt.Errorf("%w: %s", ErrNotFound, operation)
}

func conflict(operation string) error {
	return fmt.Errorf("%w: %s", ErrConflict, operation)
}

func unavailable(operation string) error {
	return fmt.Errorf("%w: %s", ErrUnavailable, operation)
}

func leaseLost(operation string) error {
	return fmt.Errorf("%w: %s", ErrLeaseLost, operation)
}
