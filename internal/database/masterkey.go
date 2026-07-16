package database

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	masterKeyVerifierID       = 1
	masterKeyVerifierSentinel = "relayctl-master-key-verifier-v1"
	masterKeyVerifierAAD      = "relayctl|master-key-verifier|v1"
)

var (
	// ErrMasterKeyMismatch indicates that the configured master key cannot
	// decrypt the verifier stored in PostgreSQL.
	ErrMasterKeyMismatch = errors.New("master key does not match database")
	// ErrMasterKeyVerifierMissing prevents a deleted verifier from being
	// silently recreated while encrypted credentials already exist.
	ErrMasterKeyVerifierMissing = errors.New("master key verifier is missing")

	errMasterKeyVerifierUnavailable = errors.New("master key verification database operation failed")
)

// EnsureMasterKey initializes the verifier only when no encrypted credentials
// exist, then validates it. It is intended for startup after migrations.
func EnsureMasterKey(ctx context.Context, pool *pgxpool.Pool, box *secretbox.Box) error {
	if box == nil {
		return errors.New("verify master key: secret box is nil")
	}
	if pool == nil {
		return errors.New("verify master key: database pool is nil")
	}

	stored, err := readMasterKeyVerifier(ctx, pool)
	if err == nil {
		return verifyMasterKeyRecord(box, stored)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return masterKeyDatabaseError(ctx, err)
	}

	var hasCredentials bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.instance_credentials)`).Scan(&hasCredentials); err != nil {
		return masterKeyDatabaseError(ctx, err)
	}
	if hasCredentials {
		return fmt.Errorf("verify master key: %w", ErrMasterKeyVerifierMissing)
	}

	candidate, err := box.Encrypt(
		[]byte(masterKeyVerifierSentinel),
		[]byte(masterKeyVerifierAAD),
	)
	if err != nil {
		return errors.New("verify master key: create verifier failed")
	}
	if candidate.KeyVersion <= 0 {
		return errors.New("verify master key: key version must be positive")
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO public.master_key_verifier (
			id, ciphertext, data_nonce, wrapped_dek, wrap_nonce, key_version
		)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO NOTHING`,
		masterKeyVerifierID,
		candidate.Ciphertext,
		candidate.DataNonce,
		candidate.WrappedKey,
		candidate.WrapNonce,
		candidate.KeyVersion,
	)
	if err != nil {
		return masterKeyDatabaseError(ctx, err)
	}

	stored, err = readMasterKeyVerifier(ctx, pool)
	if err != nil {
		return masterKeyDatabaseError(ctx, err)
	}
	return verifyMasterKeyRecord(box, stored)
}

// CheckMasterKey performs a read-only verifier check for readiness probes.
func CheckMasterKey(ctx context.Context, pool *pgxpool.Pool, box *secretbox.Box) error {
	if box == nil {
		return errors.New("verify master key: secret box is nil")
	}
	if pool == nil {
		return errors.New("verify master key: database pool is nil")
	}
	stored, err := readMasterKeyVerifier(ctx, pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("verify master key: %w", ErrMasterKeyVerifierMissing)
	}
	if err != nil {
		return masterKeyDatabaseError(ctx, err)
	}
	return verifyMasterKeyRecord(box, stored)
}

// VerifyMasterKey is kept as the startup-safe initialization alias.
func VerifyMasterKey(ctx context.Context, pool *pgxpool.Pool, box *secretbox.Box) error {
	return EnsureMasterKey(ctx, pool, box)
}

func readMasterKeyVerifier(ctx context.Context, pool *pgxpool.Pool) (domain.EncryptedCredential, error) {
	var stored domain.EncryptedCredential
	err := pool.QueryRow(ctx, `
		SELECT ciphertext, data_nonce, wrapped_dek, wrap_nonce, key_version
		FROM public.master_key_verifier
		WHERE id = $1`, masterKeyVerifierID).Scan(
		&stored.Ciphertext,
		&stored.DataNonce,
		&stored.WrappedKey,
		&stored.WrapNonce,
		&stored.KeyVersion,
	)
	return stored, err
}

func verifyMasterKeyRecord(box *secretbox.Box, stored domain.EncryptedCredential) error {
	plaintext, err := box.Decrypt(stored, []byte(masterKeyVerifierAAD))
	if err != nil || subtle.ConstantTimeCompare(plaintext, []byte(masterKeyVerifierSentinel)) != 1 {
		return fmt.Errorf("verify master key: %w", ErrMasterKeyMismatch)
	}
	return nil
}

func masterKeyDatabaseError(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("verify master key: %w", context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("verify master key: %w", context.DeadlineExceeded)
	}
	// Do not wrap the driver error: PostgreSQL constraint details may include
	// bytea parameters, and connection errors can include endpoint metadata.
	return fmt.Errorf("verify master key: %w", errMasterKeyVerifierUnavailable)
}
