package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func testTarget(server *httptest.Server) Target {
	return Target{BaseURL: server.URL, VerifyTLS: true, Timeout: time.Second}
}

func TestCLIProxyAPIProbeUsesSafeAllowlist(t *testing.T) {
	var authRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": "must-not-be-read-from-body"})
		case "/v0/management/usage-statistics-enabled":
			authRequests.Add(1)
			if r.Header.Get("Authorization") != "Bearer cpa-secret" {
				t.Errorf("unexpected Authorization header")
			}
			w.Header().Set("X-CPA-VERSION", "v7.2.72")
			_ = json.NewEncoder(w).Encode(map[string]any{"usage-statistics-enabled": true})
		case "/v0/management/config":
			t.Fatal("probe must never request the full CLIProxyAPI config")
		default:
			t.Fatalf("unexpected CPA path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	probe, err := (CLIProxyAPI{}).Probe(context.Background(), testTarget(server), Credential{"management_key": "cpa-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if probe.Version != "v7.2.72" || probe.Status != domain.HealthHealthy {
		t.Fatalf("unexpected probe: %#v", probe)
	}
	if authRequests.Load() != 1 {
		t.Fatalf("expected one authenticated request, got %d", authRequests.Load())
	}
	if !slices.Contains(probe.Capabilities, "cli_config") || !slices.Contains(probe.Capabilities, "api_key_usage") || slices.Contains(probe.Capabilities, "logs") {
		t.Fatalf("unexpected probe capabilities: %v", probe.Capabilities)
	}
}

func TestCLIProxyAPIProbeFallsBackOnlyForMissingSafeEndpoint(t *testing.T) {
	for _, missingStatus := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(missingStatus), func(t *testing.T) {
			var authRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/healthz":
					w.WriteHeader(http.StatusOK)
				case "/v0/management/usage-statistics-enabled":
					authRequests.Add(1)
					w.WriteHeader(missingStatus)
				case "/v0/management/request-retry":
					authRequests.Add(1)
					w.Header().Set("X-CPA-VERSION", "v6.9.46")
					_ = json.NewEncoder(w).Encode(map[string]any{"request-retry": 3})
				case "/v0/management/config":
					t.Fatal("probe must never request the full CLIProxyAPI config")
				default:
					t.Fatalf("unexpected CPA path %s", r.URL.Path)
				}
			}))
			defer server.Close()

			probe, err := (CLIProxyAPI{}).Probe(context.Background(), testTarget(server), Credential{"management_key": "cpa-secret"})
			if err != nil {
				t.Fatal(err)
			}
			if authRequests.Load() != 2 {
				t.Fatalf("safe endpoint attempts = %d, want 2", authRequests.Load())
			}
			if probe.Version != "v6.9.46" || slices.Contains(probe.Capabilities, "api_key_usage") {
				t.Fatalf("old CLIProxyAPI advertised unsupported usage: %#v", probe)
			}
		})
	}
}

func TestCLIProxyAPIInvalidKeyIsNotRetried(t *testing.T) {
	var authRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path != "/v0/management/usage-statistics-enabled" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		authRequests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	_, err := (CLIProxyAPI{}).Probe(context.Background(), testTarget(server), Credential{"management_key": "wrong"})
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("expected credential rejection, got %v", err)
	}
	if authRequests.Load() != 1 {
		t.Fatalf("invalid credential was retried %d times", authRequests.Load())
	}
}

func TestCPAMPProbeUsesIndependentAdminKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case "/status":
			if r.Header.Get("Authorization") != "Bearer cpamp-admin" {
				t.Errorf("missing CPAMP admin key")
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"service": "cpa-manager-plus"})
		default:
			t.Fatalf("unexpected CPAMP path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	if _, err := (CPAMP{}).Probe(context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}); err != nil {
		t.Fatal(err)
	}
}

func TestSub2APIProbeRecognizesComplianceRequired(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/api/v1/settings/public":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"version": "v0.1.153"}})
		case "/api/v1/admin/compliance":
			if r.Header.Get("x-api-key") != "sub-admin" {
				t.Errorf("missing x-api-key")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"required": true}})
		default:
			t.Fatalf("unexpected Sub2API path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	probe, err := (Sub2API{}).Probe(context.Background(), testTarget(server), Credential{"api_key": "sub-admin"})
	if err != nil {
		t.Fatal(err)
	}
	if probe.Status != domain.HealthDegraded || probe.Version != "v0.1.153" {
		t.Fatalf("unexpected probe: %#v", probe)
	}
}

func TestNewAPIProbeSendsBothManagementHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]string{"version": "v1.0.0-rc.21"}})
		case "/api/status/test":
			if r.Header.Get("Authorization") != "Bearer system-token" || r.Header.Get("New-Api-User") != "1" {
				t.Errorf("missing NewAPI management headers")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]bool{"ok": true}})
		default:
			t.Fatalf("unexpected NewAPI path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	probe, err := (NewAPI{}).Probe(context.Background(), testTarget(server), Credential{"access_token": "system-token", "user_id": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if probe.Version != "v1.0.0-rc.21" {
		t.Fatalf("unexpected version %q", probe.Version)
	}
}

func TestNewAPISuccessFalseIsFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "unauthorized"})
	}))
	defer server.Close()

	_, err := (NewAPI{}).Probe(context.Background(), testTarget(server), Credential{"access_token": "bad", "user_id": "1"})
	if err == nil {
		t.Fatal("expected success:false to fail")
	}
}
