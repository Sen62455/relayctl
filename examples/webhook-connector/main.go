package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/sdk/go/relayctl"
)

const maxWebhookBody = 1 << 20

func main() {
	secret := os.Getenv("RELAYCTL_WEBHOOK_SECRET")
	if secret == "" {
		log.Fatal("RELAYCTL_WEBHOOK_SECRET is required")
	}
	address := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if address == "" {
		address = "127.0.0.1:8090"
	}

	mux := http.NewServeMux()
	mux.Handle("POST /webhooks/relayctl", webhookHandler(secret, log.Default()))
	server := &http.Server{
		Addr:              address,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("RelayCtl webhook connector listening on http://%s/webhooks/relayctl", address)
	log.Fatal(server.ListenAndServe())
}

func webhookHandler(secret string, logger *log.Logger) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Header.Get(relayctl.WebhookVersionHeader) != relayctl.WebhookVersionV1 {
			http.Error(response, "unsupported webhook version", http.StatusBadRequest)
			return
		}
		generatedAt, err := time.Parse(time.RFC3339Nano, request.Header.Get(relayctl.WebhookTimestampHeader))
		if err != nil {
			http.Error(response, "invalid webhook timestamp", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxWebhookBody))
		if err != nil {
			http.Error(response, "invalid webhook body", http.StatusBadRequest)
			return
		}
		if err := relayctl.VerifyWebhook(body, request.Header.Get(relayctl.WebhookSignatureHeader), secret); err != nil {
			http.Error(response, "invalid webhook signature", http.StatusUnauthorized)
			return
		}

		var envelope relayctl.WebhookEnvelope
		decoder := json.NewDecoder(bytes.NewReader(body))
		if err := decoder.Decode(&envelope); err != nil || envelope.SchemaVersion != 1 || envelope.EventType == "" || envelope.GeneratedAt.IsZero() || !generatedAt.Equal(envelope.GeneratedAt) {
			http.Error(response, "invalid webhook payload", http.StatusBadRequest)
			return
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			http.Error(response, "invalid webhook payload", http.StatusBadRequest)
			return
		}
		if err := validateWebhookDelivery(request, envelope); err != nil {
			http.Error(response, "invalid webhook payload", http.StatusBadRequest)
			return
		}
		if err := processWebhook(request, envelope); err != nil {
			logger.Printf("webhook processing failed: %v", err)
			http.Error(response, "temporary processing failure", http.StatusServiceUnavailable)
			return
		}
		logger.Printf("processed RelayCtl webhook delivery=%q type=%q test=%t", request.Header.Get(relayctl.WebhookDeliveryHeader), envelope.EventType, envelope.Test)
		response.WriteHeader(http.StatusNoContent)
	})
}

func validateWebhookDelivery(request *http.Request, envelope relayctl.WebhookEnvelope) error {
	deliveryValues := request.Header.Values(relayctl.WebhookDeliveryHeader)
	if len(deliveryValues) != 1 || strings.TrimSpace(deliveryValues[0]) == "" {
		return errors.New("delivery ID is missing")
	}
	incidentMissing := len(envelope.Incident) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Incident), []byte("null"))
	switch envelope.EventType {
	case "test":
		if !envelope.Test || !incidentMissing {
			return errors.New("test webhook shape is invalid")
		}
	case "opened", "acknowledged", "silenced", "resolved", "automation_failed":
		if envelope.Test || incidentMissing {
			return fmt.Errorf("incident is missing for event type %q", envelope.EventType)
		}
	default:
		return fmt.Errorf("event type %q is unsupported", envelope.EventType)
	}
	return nil
}

func processWebhook(_ *http.Request, _ relayctl.WebhookEnvelope) error {
	// Replace this with a durable, idempotent queue. Use the delivery header as
	// the deduplication key and acknowledge only after the enqueue commits.
	return nil
}
