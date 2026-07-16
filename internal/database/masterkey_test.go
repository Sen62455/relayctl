package database

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestVerifyMasterKeyRecord(t *testing.T) {
	box := testMasterKeyBox(t, 0x42, 1)
	stored, err := box.Encrypt(
		[]byte(masterKeyVerifierSentinel),
		[]byte(masterKeyVerifierAAD),
	)
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	if err := verifyMasterKeyRecord(box, stored); err != nil {
		t.Fatalf("verifyMasterKeyRecord() error = %v", err)
	}
}

func TestVerifyMasterKeyRecordRejectsWrongKeyWithoutLeakingCryptoError(t *testing.T) {
	correctBox := testMasterKeyBox(t, 0x42, 1)
	wrongBox := testMasterKeyBox(t, 0x24, 1)
	stored, err := correctBox.Encrypt(
		[]byte(masterKeyVerifierSentinel),
		[]byte(masterKeyVerifierAAD),
	)
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	err = verifyMasterKeyRecord(wrongBox, stored)
	if !errors.Is(err, ErrMasterKeyMismatch) {
		t.Fatalf("verifyMasterKeyRecord() error = %v, want %v", err, ErrMasterKeyMismatch)
	}
	if strings.Contains(strings.ToLower(err.Error()), "authentication") {
		t.Fatalf("error leaks decryption detail: %v", err)
	}
}

func TestVerifyMasterKeyRecordRejectsWrongSentinel(t *testing.T) {
	box := testMasterKeyBox(t, 0x42, 1)
	stored, err := box.Encrypt([]byte("not-the-verifier"), []byte(masterKeyVerifierAAD))
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}

	if err := verifyMasterKeyRecord(box, stored); !errors.Is(err, ErrMasterKeyMismatch) {
		t.Fatalf("verifyMasterKeyRecord() error = %v, want %v", err, ErrMasterKeyMismatch)
	}
}

func TestVerifyMasterKeyValidatesDependencies(t *testing.T) {
	box := testMasterKeyBox(t, 0x42, 1)
	if err := VerifyMasterKey(context.Background(), nil, box); err == nil {
		t.Fatal("VerifyMasterKey() with nil pool returned nil")
	}
	if err := VerifyMasterKey(context.Background(), nil, nil); err == nil {
		t.Fatal("VerifyMasterKey() with nil box returned nil")
	}
}

func TestVerifyMasterKeyDoesNotExposeDatabaseConnectionDetails(t *testing.T) {
	const databaseURL = "postgres://sensitive-user:sensitive-password@127.0.0.1:1/sensitive-db?sslmode=disable"
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("ParseConfig() error = %v", err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatalf("NewWithConfig() error = %v", err)
	}
	pool.Close()

	err = VerifyMasterKey(context.Background(), pool, testMasterKeyBox(t, 0x42, 1))
	if err == nil {
		t.Fatal("VerifyMasterKey() with closed pool returned nil")
	}
	for _, secret := range []string{"sensitive-user", "sensitive-password", "sensitive-db", "127.0.0.1"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error exposes connection detail %q: %v", secret, err)
		}
	}
}

func testMasterKeyBox(t *testing.T, fill byte, keyVersion int) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{fill}, secretbox.KeySize), keyVersion)
	if err != nil {
		t.Fatalf("secretbox.New() error = %v", err)
	}
	return box
}
