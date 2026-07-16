package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Sen62455/relayctl/sdk/go/relayctl"
)

func TestWebhookHandler(t *testing.T) {
	const secret = "example-secret"
	body := []byte(`{"schemaVersion":1,"eventType":"test","generatedAt":"2026-07-16T01:02:03Z","test":true}`)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)

	request := httptest.NewRequest(http.MethodPost, "/webhooks/relayctl", bytes.NewReader(body))
	request.Header.Set(relayctl.WebhookVersionHeader, relayctl.WebhookVersionV1)
	request.Header.Set(relayctl.WebhookDeliveryHeader, "delivery-1")
	request.Header.Set(relayctl.WebhookTimestampHeader, "2026-07-16T01:02:03Z")
	request.Header.Set(relayctl.WebhookSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response := httptest.NewRecorder()
	webhookHandler(secret, log.New(io.Discard, "", 0)).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %q", response.Code, response.Body.String())
	}
}

func TestWebhookHandlerRejectsInvalidSignature(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/webhooks/relayctl", bytes.NewBufferString(`{"schemaVersion":1}`))
	request.Header.Set(relayctl.WebhookVersionHeader, relayctl.WebhookVersionV1)
	request.Header.Set(relayctl.WebhookDeliveryHeader, "delivery-1")
	request.Header.Set(relayctl.WebhookTimestampHeader, "2026-07-16T01:02:03Z")
	request.Header.Set(relayctl.WebhookSignatureHeader, "sha256="+string(make([]byte, 64)))
	response := httptest.NewRecorder()
	webhookHandler("example-secret", log.New(io.Discard, "", 0)).ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", response.Code)
	}
}

func TestWebhookHandlerRejectsTimestampMismatch(t *testing.T) {
	const secret = "example-secret"
	body := []byte(`{"schemaVersion":1,"eventType":"test","generatedAt":"2026-07-16T01:02:03Z","test":true}`)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)

	request := httptest.NewRequest(http.MethodPost, "/webhooks/relayctl", bytes.NewReader(body))
	request.Header.Set(relayctl.WebhookVersionHeader, relayctl.WebhookVersionV1)
	request.Header.Set(relayctl.WebhookDeliveryHeader, "delivery-1")
	request.Header.Set(relayctl.WebhookTimestampHeader, "2026-07-16T01:03:03Z")
	request.Header.Set(relayctl.WebhookSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response := httptest.NewRecorder()
	webhookHandler(secret, log.New(io.Discard, "", 0)).ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", response.Code)
	}
}

func TestWebhookHandlerRejectsMissingDeliveryAsBadRequest(t *testing.T) {
	const secret = "example-secret"
	body := []byte(`{"schemaVersion":1,"eventType":"test","generatedAt":"2026-07-16T01:02:03Z","test":true}`)
	request := signedWebhookRequest(t, body, secret)
	request.Header.Del(relayctl.WebhookDeliveryHeader)
	response := httptest.NewRecorder()
	webhookHandler(secret, log.New(io.Discard, "", 0)).ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %q", response.Code, response.Body.String())
	}
}

func TestWebhookHandlerRejectsMissingIncidentAsBadRequest(t *testing.T) {
	const secret = "example-secret"
	body := []byte(`{"schemaVersion":1,"eventType":"opened","generatedAt":"2026-07-16T01:02:03Z"}`)
	request := signedWebhookRequest(t, body, secret)
	response := httptest.NewRecorder()
	webhookHandler(secret, log.New(io.Discard, "", 0)).ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %q", response.Code, response.Body.String())
	}
}

func signedWebhookRequest(t *testing.T, body []byte, secret string) *http.Request {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	request := httptest.NewRequest(http.MethodPost, "/webhooks/relayctl", bytes.NewReader(body))
	request.Header.Set(relayctl.WebhookVersionHeader, relayctl.WebhookVersionV1)
	request.Header.Set(relayctl.WebhookDeliveryHeader, "delivery-1")
	request.Header.Set(relayctl.WebhookTimestampHeader, "2026-07-16T01:02:03Z")
	request.Header.Set(relayctl.WebhookSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return request
}
