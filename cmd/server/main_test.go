package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateListenAddress(t *testing.T) {
	tests := []struct {
		address string
		remote  bool
		valid   bool
	}{
		{address: "127.0.0.1:8080", valid: true},
		{address: "localhost:8080", valid: true},
		{address: "[::1]:8080", valid: true},
		{address: "0.0.0.0:8080", valid: false},
		{address: "0.0.0.0:8080", remote: true, valid: true},
		{address: ":8080", valid: false},
		{address: ":8080", remote: true, valid: false},
		{address: "192.168.1.10:8080", valid: false},
		{address: "192.168.1.10:8080", remote: true, valid: true},
	}
	for _, test := range tests {
		t.Run(test.address, func(t *testing.T) {
			err := validateListenAddress(test.address, test.remote)
			if (err == nil) != test.valid {
				t.Fatalf("validateListenAddress(%q) error = %v, valid = %v", test.address, err, test.valid)
			}
		})
	}
}

func TestValidateRemoteSessionSecurity(t *testing.T) {
	tests := []struct {
		name          string
		allowRemote   bool
		sessionSecure bool
		valid         bool
	}{
		{name: "local HTTP", valid: true},
		{name: "local secure cookie", sessionSecure: true, valid: true},
		{name: "remote secure cookie", allowRemote: true, sessionSecure: true, valid: true},
		{name: "remote insecure cookie", allowRemote: true, valid: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateRemoteSessionSecurity(test.allowRemote, test.sessionSecure)
			if (err == nil) != test.valid {
				t.Fatalf("validateRemoteSessionSecurity(%v, %v) error = %v, valid = %v", test.allowRemote, test.sessionSecure, err, test.valid)
			}
			if err != nil && err.Error() != "APIM_ALLOW_REMOTE=true requires APIM_SESSION_SECURE=true" {
				t.Fatalf("unexpected configuration error: %v", err)
			}
		})
	}
}

func TestMetricsAccessHandlerDefaultsToLoopbackClients(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		allowed    bool
	}{
		{name: "IPv4 loopback", remoteAddr: "127.0.0.1:43123", allowed: true},
		{name: "IPv6 loopback", remoteAddr: "[::1]:43123", allowed: true},
		{name: "bare loopback address", remoteAddr: "127.0.0.1", allowed: true},
		{name: "mapped IPv4 loopback", remoteAddr: "[::ffff:127.0.0.1]:43123", allowed: true},
		{name: "external IPv4", remoteAddr: "192.0.2.10:43123"},
		{name: "external IPv6", remoteAddr: "[2001:db8::10]:43123"},
		{name: "hostname is not an authenticated peer address", remoteAddr: "localhost:43123"},
		{name: "missing peer address", remoteAddr: ""},
		{name: "malformed peer address", remoteAddr: "not-an-address"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			called := false
			handler := metricsAccessHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			}), false)
			request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			request.RemoteAddr = test.remoteAddr
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			if test.allowed {
				if response.Code != http.StatusNoContent || !called {
					t.Fatalf("status = %d, downstream called = %v", response.Code, called)
				}
				return
			}
			if response.Code != http.StatusForbidden || called {
				t.Fatalf("status = %d, downstream called = %v", response.Code, called)
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", response.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestMetricsAccessHandlerRemoteOptInUsesTCPPeerNotForwardedHeaders(t *testing.T) {
	called := false
	downstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	request.RemoteAddr = "203.0.113.20:43123"
	request.Header.Set("X-Forwarded-For", "127.0.0.1")
	request.Header.Set("X-Real-IP", "127.0.0.1")

	response := httptest.NewRecorder()
	metricsAccessHandler(downstream, false).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || called {
		t.Fatalf("spoofed forwarding headers bypassed restriction: status = %d, called = %v", response.Code, called)
	}

	response = httptest.NewRecorder()
	metricsAccessHandler(downstream, true).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || !called {
		t.Fatalf("remote opt-in status = %d, downstream called = %v", response.Code, called)
	}
}

func TestBackupDatabaseSettings(t *testing.T) {
	applicationURL := "postgres://app@db:5432/relayctl?sslmode=disable"
	t.Setenv("APIM_BACKUP_DATABASE_URL", "")
	t.Setenv("APIM_BACKUP_VERIFY_DATABASE_URL", "")
	t.Setenv("APIM_BACKUP_RESTORE_ROLE", "")
	backupURL, verifyURL, role := backupDatabaseSettings(applicationURL)
	if backupURL != applicationURL || verifyURL != applicationURL || role != "" {
		t.Fatalf("fallback settings=%q %q %q", backupURL, verifyURL, role)
	}
	t.Setenv("APIM_BACKUP_DATABASE_URL", " postgres://maintenance@db:5432/relayctl?sslmode=disable ")
	t.Setenv("APIM_BACKUP_VERIFY_DATABASE_URL", " postgres://reader@db:5432/relayctl?sslmode=disable ")
	t.Setenv("APIM_BACKUP_RESTORE_ROLE", " relayctl_app ")
	backupURL, verifyURL, role = backupDatabaseSettings(applicationURL)
	if backupURL != "postgres://maintenance@db:5432/relayctl?sslmode=disable" || verifyURL != "postgres://reader@db:5432/relayctl?sslmode=disable" || role != "relayctl_app" {
		t.Fatalf("override settings=%q %q %q", backupURL, verifyURL, role)
	}
}
