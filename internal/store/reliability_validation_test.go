package store

import (
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestValidateRequestObservationsAcceptsOfficialContracts(t *testing.T) {
	for _, observation := range []domain.RequestObservation{
		validStoredRequestObservation(domain.RequestSourceNewAPILogs),
		validStoredRequestObservation(domain.RequestSourceSub2APIOps),
		validStoredRequestObservation(domain.RequestSourceCPALogs),
	} {
		if err := validateRequestObservations([]domain.RequestObservation{observation}); err != nil {
			t.Fatalf("official %s observation rejected: %v", observation.Source, err)
		}
	}
}

func TestValidateRequestObservationsAcceptsUppercaseCurrency(t *testing.T) {
	charge := int64(125_000)
	observation := validStoredRequestObservation(domain.RequestSourceNewAPILogs)
	observation.ChargeMicrounits = &charge
	observation.Currency = "USD"

	if err := validateRequestObservations([]domain.RequestObservation{observation}); err != nil {
		t.Fatalf("uppercase currency was rejected: %v", err)
	}

	observation.Currency = "usd"
	if err := validateRequestObservations([]domain.RequestObservation{observation}); err == nil {
		t.Fatal("lowercase currency was accepted")
	}
}

func TestValidateRequestObservationsRejectsUnexpectedOrSensitiveFields(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*domain.RequestObservation)
	}{
		{name: "unknown source", mutate: func(value *domain.RequestObservation) { value.Source = "custom_logs" }},
		{name: "wrong layer", mutate: func(value *domain.RequestObservation) { value.MeasurementLayer = domain.MeasurementUpstream }},
		{name: "unknown dimension", mutate: func(value *domain.RequestObservation) { value.Dimensions["authorization"] = "secret" }},
		{name: "control character", mutate: func(value *domain.RequestObservation) { value.Model = "gpt-5\nsecret" }},
		{name: "oversized error code", mutate: func(value *domain.RequestObservation) { value.ErrorCode = strings.Repeat("x", 97) }},
		{name: "fingerprint flag mismatch", mutate: func(value *domain.RequestObservation) { value.Dimensions["requestIdAvailable"] = false }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			observation := validStoredRequestObservation(domain.RequestSourceNewAPILogs)
			test.mutate(&observation)
			if err := validateRequestObservations([]domain.RequestObservation{observation}); err == nil {
				t.Fatal("unsafe observation was accepted")
			}
		})
	}
}

func validStoredRequestObservation(source string) domain.RequestObservation {
	latency := int64(120)
	observation := domain.RequestObservation{
		Source: source, SourceKey: strings.Repeat("1", 64), OccurredAt: time.Now().UTC(),
		Outcome: domain.RequestOutcomeSuccess, StatusCode: 200, ErrorClass: domain.ErrorClassNone,
		ClassificationConfidence: domain.ConfidenceExact, LatencyMS: &latency,
		MeasurementLayer: domain.MeasurementEdge, RequestFingerprint: strings.Repeat("a", 64),
		Model: "gpt-5", Dimensions: map[string]any{},
	}
	switch source {
	case domain.RequestSourceNewAPILogs:
		observation.Channel = "7"
		observation.Dimensions = map[string]any{
			"stream": true, "requestIdAvailable": true, "upstreamRequestIdAvailable": false,
			"sourceContract": "newapi_log_v1",
		}
	case domain.RequestSourceSub2APIOps:
		observation.MeasurementLayer = domain.MeasurementUpstream
		observation.Account, observation.Group = "3", "4"
		observation.Dimensions = map[string]any{
			"platform": "openai", "stream": true, "requestIdAvailable": true,
			"sourceContract": "sub2api_ops_requests_v1", "initialLookbackTruncated": true,
		}
	case domain.RequestSourceCPALogs:
		observation.MeasurementLayer = domain.MeasurementUpstream
		observation.Model = ""
		observation.Dimensions = map[string]any{
			"safeSummary": true, "rawLogStored": false, "pathStored": false,
			"modelAvailable": false, "channelAvailable": false,
			"timestampTimezone": "relayctl_local", "sourceContract": "cliproxyapi_gin_summary_v1",
		}
	}
	return observation
}
