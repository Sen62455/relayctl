package application

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

func TestAlertEvaluationDeduplicatesAndRecordsLifecycle(t *testing.T) {
	dataStore := store.NewMemory()
	box, err := secretbox.New(bytes.Repeat([]byte{0x41}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(dataStore, box, connectors.NewRegistry(), false)
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Alert edge", BaseURL: "https://alert.example.test",
		Credential: connectors.Credential{"access_token": "test-token", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SaveProbeResult(context.Background(), domain.ProbeRecord{
		InstanceID: instance.ID, ExpectedConfigRevision: instance.ConfigRevision,
		Probe: domain.ProbeResult{Status: domain.HealthDown, Message: "safe failure", CheckedAt: now},
	}); err != nil {
		t.Fatal(err)
	}

	changed, err := service.EvaluateAlerts(context.Background())
	if err != nil || len(changed) != 1 {
		t.Fatalf("first evaluation changed=%d err=%v", len(changed), err)
	}
	page, err := service.ListAlertIncidents(context.Background(), domain.AlertIncidentFilter{Status: "active", Limit: 20})
	if err != nil || len(page.Items) != 1 || page.Items[0].RuleType != domain.AlertRuleInstanceDown {
		t.Fatalf("unexpected active incidents: %+v err=%v", page, err)
	}
	incident := page.Items[0]

	now = now.Add(30 * time.Second)
	changed, err = service.EvaluateAlerts(context.Background())
	if err != nil || len(changed) != 0 {
		t.Fatalf("repeat evaluation created a change: %+v err=%v", changed, err)
	}
	page, _ = service.ListAlertIncidents(context.Background(), domain.AlertIncidentFilter{Status: "active", Limit: 20})
	if len(page.Items) != 1 || page.Items[0].ID != incident.ID || page.Items[0].OccurrenceCount != 2 {
		t.Fatalf("alert was not deduplicated: %+v", page.Items)
	}

	acknowledged, err := service.AcknowledgeAlertIncident(context.Background(), incident.ID)
	if err != nil || acknowledged.Status != domain.AlertIncidentAcknowledged {
		t.Fatalf("acknowledge failed: %+v err=%v", acknowledged, err)
	}
	silenced, err := service.SilenceAlertIncident(context.Background(), incident.ID, now.Add(time.Hour))
	if err != nil || silenced.Status != domain.AlertIncidentSilenced || silenced.SilencedUntil == nil {
		t.Fatalf("silence failed: %+v err=%v", silenced, err)
	}

	now = now.Add(time.Minute)
	if _, err := dataStore.SaveProbeResult(context.Background(), domain.ProbeRecord{
		InstanceID: instance.ID, ExpectedConfigRevision: instance.ConfigRevision,
		Probe: domain.ProbeResult{Status: domain.HealthHealthy, Message: "ok", CheckedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	changed, err = service.EvaluateAlerts(context.Background())
	if err != nil || len(changed) != 1 || changed[0].Status != domain.AlertIncidentResolved {
		t.Fatalf("recovery failed: %+v err=%v", changed, err)
	}
	timeline, err := service.ListAlertTimeline(context.Background(), incident.ID)
	if err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{"opened": false, "acknowledged": false, "silenced": false, "resolved": false}
	for _, event := range timeline {
		if _, exists := wanted[event.Type]; exists {
			wanted[event.Type] = true
		}
	}
	for eventType, present := range wanted {
		if !present {
			t.Fatalf("timeline missing %s: %+v", eventType, timeline)
		}
	}
}

func TestWebhookNotificationIsSignedAndSecretsAreNotReturned(t *testing.T) {
	const secret = "webhook-test-secret"
	var requests atomic.Int32
	var expectedDeliveryID string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read webhook body: %v", err)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(body)
		wantSignature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if got := r.Header.Get("X-RelayCtl-Signature"); got != wantSignature {
			t.Errorf("signature = %q, want %q", got, wantSignature)
		}
		var payload notificationPayload
		if err := json.Unmarshal(body, &payload); err != nil || !payload.Test || payload.SchemaVersion != 1 {
			t.Errorf("unexpected webhook payload: %+v err=%v", payload, err)
		}
		if got := r.Header.Get("X-RelayCtl-Webhook-Version"); got != "1" {
			t.Errorf("webhook version = %q, want 1", got)
		}
		if got := r.Header.Get("X-RelayCtl-Delivery"); got != expectedDeliveryID {
			t.Errorf("delivery ID = %q, want %q", got, expectedDeliveryID)
		}
		timestamp, err := time.Parse(time.RFC3339Nano, r.Header.Get("X-RelayCtl-Timestamp"))
		if err != nil {
			t.Errorf("parse webhook timestamp: %v", err)
		} else if !timestamp.Equal(payload.GeneratedAt) {
			t.Errorf("webhook timestamp = %s, want %s", timestamp, payload.GeneratedAt)
		}
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()

	dataStore := store.NewMemory()
	box, err := secretbox.New(bytes.Repeat([]byte{0x52}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(dataStore, box, connectors.NewRegistry(), false)
	channel, err := service.CreateNotificationChannel(context.Background(), CreateNotificationChannelInput{
		Name: "Signed webhook", Type: domain.NotificationWebhook,
		Config: map[string]any{"url": receiver.URL, "secret": secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(channel)
	if bytes.Contains(encoded, []byte(secret)) || bytes.Contains(encoded, []byte(receiver.URL)) {
		t.Fatalf("channel response leaked config: %s", encoded)
	}
	delivery, err := service.QueueTestNotification(context.Background(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectedDeliveryID = delivery.ID
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service.runNotificationBatch(context.Background(), "notification-test", logger)
	if requests.Load() != 1 {
		t.Fatalf("webhook requests = %d, want 1", requests.Load())
	}
	deliveries, err := service.ListNotificationDeliveries(context.Background(), domain.NotificationDeliveryFilter{Limit: 10})
	if err != nil || len(deliveries) != 1 || deliveries[0].Status != "delivered" || deliveries[0].AttemptCount != 1 {
		t.Fatalf("unexpected deliveries: %+v err=%v", deliveries, err)
	}
}

func TestWebhookNotificationRejectsNonLoopbackHTTP(t *testing.T) {
	if _, _, err := normalizeNotificationConfig(domain.NotificationWebhook, map[string]any{
		"url": "http://webhook.example.test/relayctl",
	}); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("remote HTTP webhook error = %v", err)
	}
	for _, endpoint := range []string{
		"https://webhook.example.test/relayctl",
		"http://localhost:8090/webhooks/relayctl",
		"http://127.0.0.1:8090/webhooks/relayctl",
	} {
		if _, _, err := normalizeNotificationConfig(domain.NotificationWebhook, map[string]any{"url": endpoint}); err != nil {
			t.Fatalf("allowed webhook URL %q was rejected: %v", endpoint, err)
		}
	}
}
