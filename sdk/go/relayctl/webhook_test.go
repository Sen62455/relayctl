package relayctl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

func TestVerifyWebhook(t *testing.T) {
	body := []byte(`{"schemaVersion":1,"eventType":"opened"}`)
	mac := hmac.New(sha256.New, []byte("webhook-secret"))
	_, _ = mac.Write(body)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if err := VerifyWebhook(body, signature, "webhook-secret"); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyWebhook(append(body, '\n'), signature, "webhook-secret"); !errors.Is(err, ErrInvalidWebhookSignature) {
		t.Fatalf("tampered body error = %v", err)
	}
	if err := VerifyWebhook(body, "sha256=not-hex", "webhook-secret"); !errors.Is(err, ErrInvalidWebhookSignature) {
		t.Fatalf("malformed signature error = %v", err)
	}
	if err := VerifyWebhook(body, signature, ""); !errors.Is(err, ErrInvalidWebhookSecret) {
		t.Fatalf("empty secret error = %v", err)
	}
}
