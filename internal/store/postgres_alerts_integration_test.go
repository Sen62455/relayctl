package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresAlertLifecycleAndNotificationQueue(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	dataStore := NewPostgres(pool)

	instanceID := "8a6407d0-e6bd-4f2e-b0c1-aaf2f6b01a01"
	channelID := "8a6407d0-e6bd-4f2e-b0c1-aaf2f6b01a02"
	fingerprint := "postgres-alert-integration-fingerprint"
	now := time.Now().UTC().Truncate(time.Microsecond)
	cleanup := func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM notification_deliveries WHERE channel_id = $1`, channelID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM notification_channels WHERE id = $1`, channelID)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM alert_incidents WHERE fingerprint = $1`, fingerprint)
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM instances WHERE id = $1`, instanceID)
	}
	cleanup()
	defer cleanup()

	instance := domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Postgres alert integration", BaseURL: "https://postgres-alert.example.test",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthDown, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := dataStore.CreateInstance(ctx, instance, nil); err != nil {
		t.Fatal(err)
	}
	ruleID := "00000000-0000-4000-9000-000000000901"
	signal := domain.AlertSignal{
		Fingerprint: fingerprint, RuleID: ruleID, Severity: domain.AlertSeverityCritical,
		Title: "Postgres test incident", Detail: "integration condition is active",
		InstanceID: instanceID, Value: 1, Threshold: 1, Context: map[string]any{"safe": true},
	}
	changed, err := dataStore.ReconcileAlertSignals(ctx, []string{ruleID}, []domain.AlertSignal{signal}, now)
	if err != nil || len(changed) != 1 || changed[0].Status != domain.AlertIncidentOpen {
		t.Fatalf("open incident: %+v err=%v", changed, err)
	}
	incidentID := changed[0].ID
	changed, err = dataStore.ReconcileAlertSignals(ctx, []string{ruleID}, []domain.AlertSignal{signal}, now.Add(time.Minute))
	if err != nil || len(changed) != 0 {
		t.Fatalf("deduplicate incident: %+v err=%v", changed, err)
	}
	acknowledged, err := dataStore.AcknowledgeAlertIncident(ctx, incidentID, "integration-test", now.Add(2*time.Minute))
	if err != nil || acknowledged.Status != domain.AlertIncidentAcknowledged {
		t.Fatalf("acknowledge incident: %+v err=%v", acknowledged, err)
	}
	changed, err = dataStore.ReconcileAlertSignals(ctx, []string{ruleID}, nil, now.Add(3*time.Minute))
	if err != nil || len(changed) != 1 || changed[0].Status != domain.AlertIncidentResolved {
		t.Fatalf("resolve incident: %+v err=%v", changed, err)
	}
	timeline, err := dataStore.ListAlertTimeline(ctx, incidentID)
	if err != nil || len(timeline) < 3 {
		t.Fatalf("timeline: %+v err=%v", timeline, err)
	}

	channel := domain.NotificationChannel{
		ID: channelID, Name: "Postgres test webhook", Type: domain.NotificationWebhook,
		Enabled: true, Target: "example.test", CreatedAt: now, UpdatedAt: now,
	}
	if _, err := dataStore.CreateNotificationChannel(ctx, channel, testCredential(9)); err != nil {
		t.Fatal(err)
	}
	delivery, err := dataStore.QueueTestNotification(ctx, channelID, now)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := dataStore.ClaimNotificationDeliveries(ctx, "postgres-alert-test", 1, time.Minute)
	if err != nil || len(claimed) != 1 || claimed[0].ID != delivery.ID {
		t.Fatalf("claim delivery: %+v err=%v", claimed, err)
	}
	if err := dataStore.CompleteNotificationDelivery(ctx, domain.NotificationDeliveryCompletion{
		DeliveryID: delivery.ID, Worker: claimed[0].LeaseOwner, AttemptedAt: now.Add(time.Second),
		Delivered: true, ResponseStatus: 204,
	}); err != nil {
		t.Fatal(err)
	}
	deliveries, err := dataStore.ListNotificationDeliveries(ctx, domain.NotificationDeliveryFilter{ChannelID: channelID, Limit: 10})
	if err != nil || len(deliveries) != 1 || deliveries[0].Status != "delivered" {
		t.Fatalf("completed deliveries: %+v err=%v", deliveries, err)
	}
}
