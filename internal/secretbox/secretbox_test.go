package secretbox

import (
	"bytes"
	"testing"
)

func TestEnvelopeEncryptionRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, KeySize)
	box, err := New(key, 7)
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte(`{"access_token":"top-secret"}`)
	aad := []byte("relayctl|instance-1|newapi")
	encrypted, err := box.Encrypt(plaintext, aad)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encrypted.Ciphertext, []byte("top-secret")) || bytes.Contains(encrypted.WrappedKey, []byte("top-secret")) {
		t.Fatal("encrypted value contains plaintext")
	}
	decrypted, err := box.Decrypt(encrypted, aad)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decrypted, plaintext) {
		t.Fatalf("round trip mismatch: %q", decrypted)
	}
}

func TestEnvelopeEncryptionRejectsTamperingAndWrongAAD(t *testing.T) {
	key := bytes.Repeat([]byte{0x24}, KeySize)
	box, _ := New(key, 1)
	encrypted, err := box.Encrypt([]byte("secret"), []byte("instance-a"))
	if err != nil {
		t.Fatal(err)
	}

	tampered := encrypted
	tampered.Ciphertext = append([]byte(nil), encrypted.Ciphertext...)
	tampered.Ciphertext[0] ^= 0xff
	if _, err := box.Decrypt(tampered, []byte("instance-a")); err == nil {
		t.Fatal("expected tampered ciphertext to fail")
	}
	if _, err := box.Decrypt(encrypted, []byte("instance-b")); err == nil {
		t.Fatal("expected wrong AAD to fail")
	}
}
