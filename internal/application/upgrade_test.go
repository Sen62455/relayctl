package application

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/store"
)

func TestCheckUpgradeUsesETagAndKeepsCachedRelease(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		if requestCount == 2 {
			if got := r.Header.Get("If-None-Match"); got != `"release-2"` {
				t.Fatalf("unexpected If-None-Match: %q", got)
			}
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"release-2"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"tag_name":"v2.0.0","name":"RelayCtl 2","html_url":"https://github.com/Sen62455/relayctl/releases/tag/v2.0.0","published_at":"2026-07-01T00:00:00Z"}`)
	}))
	defer server.Close()

	service := NewService(store.NewMemory(), nil, nil, false)
	if err := service.ConfigureUpgrade(UpgradeConfig{Enabled: true, CurrentVersion: "1.4.0"}); err != nil {
		t.Fatal(err)
	}
	service.upgrade.mu.Lock()
	service.upgrade.endpoint = server.URL
	service.upgrade.mu.Unlock()
	service.now = func() time.Time { return time.Date(2026, 7, 16, 1, 2, 3, 0, time.UTC) }

	first, err := service.CheckUpgrade(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "update_available" || !first.UpdateAvailable || first.LatestVersion != "v2.0.0" {
		t.Fatalf("unexpected first status: %+v", first)
	}
	second, err := service.CheckUpgrade(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.LatestVersion != first.LatestVersion || second.Status != "update_available" {
		t.Fatalf("304 discarded cached release: %+v", second)
	}
}

func TestCheckUpgradeDoesNotFollowRedirectOrExposeResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/private", http.StatusFound)
	}))
	defer server.Close()
	service := NewService(store.NewMemory(), nil, nil, false)
	if err := service.ConfigureUpgrade(UpgradeConfig{Enabled: true, CurrentVersion: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	service.upgrade.mu.Lock()
	service.upgrade.endpoint = server.URL
	service.upgrade.mu.Unlock()
	status, err := service.CheckUpgrade(context.Background())
	if err == nil || status.Status != "error" || status.ErrorCode != "upstream_error" {
		t.Fatalf("unexpected redirect result: status=%+v err=%v", status, err)
	}
}

func TestCompareSemanticVersionsStableAfterPrerelease(t *testing.T) {
	comparison, err := compareSemanticVersions("v1.2.3-rc.1", "1.2.3")
	if err != nil || comparison >= 0 {
		t.Fatalf("comparison=%d err=%v", comparison, err)
	}
}
