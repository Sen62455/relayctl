package relayctl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

const (
	WebhookVersionHeader   = "X-RelayCtl-Webhook-Version"
	WebhookDeliveryHeader  = "X-RelayCtl-Delivery"
	WebhookTimestampHeader = "X-RelayCtl-Timestamp"
	WebhookSignatureHeader = "X-RelayCtl-Signature"
	WebhookVersionV1       = "1"
)

var (
	ErrInvalidWebhookSecret    = errors.New("relayctl: webhook secret is required")
	ErrInvalidWebhookSignature = errors.New("relayctl: webhook signature is invalid")
)

// VerifyWebhook validates a RelayCtl webhook v1 signature over the exact raw
// request body. Call it before JSON decoding or any body transformation.
func VerifyWebhook(body []byte, signature, secret string) error {
	if secret == "" {
		return ErrInvalidWebhookSecret
	}
	if !strings.HasPrefix(signature, "sha256=") || len(signature) != len("sha256=")+sha256.Size*2 {
		return ErrInvalidWebhookSignature
	}
	if signature != strings.ToLower(signature) {
		return ErrInvalidWebhookSignature
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(signature, "sha256="))
	if err != nil || len(provided) != sha256.Size {
		return ErrInvalidWebhookSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	if !hmac.Equal(provided, mac.Sum(nil)) {
		return ErrInvalidWebhookSignature
	}
	return nil
}
