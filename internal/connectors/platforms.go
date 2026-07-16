package connectors

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

// CLIProxyAPI intentionally avoids /v0/management/usage-queue because reading it consumes queued data.
type CLIProxyAPI struct{}

func (CLIProxyAPI) Kind() domain.PlatformKind { return domain.PlatformCLIProxyAPI }

func (CLIProxyAPI) Probe(ctx context.Context, target Target, credential Credential) (domain.ProbeResult, error) {
	key, err := requiredCredential(credential, "management_key", "management key")
	if err != nil {
		return domain.ProbeResult{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	started := time.Now()
	healthResponse, healthErr := client.getSensitiveResponse(ctx, "/healthz", nil)
	if healthErr != nil && !IsStatus(healthErr, http.StatusNotFound) {
		return domain.ProbeResult{}, healthErr
	}
	version := ""
	if healthErr == nil {
		version = strings.TrimSpace(healthResponse.Header.Get("X-CPA-VERSION"))
		clear(healthResponse.Body)
	}

	probePaths := make([]string, 0, len(cpaSafeConfigFields)+1)
	for _, field := range cpaSafeConfigFields {
		probePaths = append(probePaths, field.Path)
	}
	probePaths = append(probePaths, "/v0/management/debug")
	var compatibilityErr error
	configAvailable := false
	for _, path := range probePaths {
		response, err := client.getSensitiveResponse(ctx, path, managementHeaders(key))
		if err != nil {
			if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
				compatibilityErr = err
				continue
			}
			return domain.ProbeResult{}, err
		}
		if authenticatedVersion := strings.TrimSpace(response.Header.Get("X-CPA-VERSION")); authenticatedVersion != "" {
			version = authenticatedVersion
		}
		clear(response.Body)
		configAvailable = path != "/v0/management/debug"
		compatibilityErr = nil
		break
	}
	if compatibilityErr != nil {
		return domain.ProbeResult{}, compatibilityErr
	}

	capabilities := []string{"health", "auth_files"}
	if version != "" {
		capabilities = append(capabilities, "version")
	}
	if configAvailable {
		capabilities = append(capabilities, "cli_config")
	}
	if cpaVersionAtLeast(version, 6, 9, 47) {
		capabilities = append(capabilities, "api_key_usage")
	}
	return result(started, version, capabilities), nil
}

type CPAMP struct{}

func (CPAMP) Kind() domain.PlatformKind { return domain.PlatformCPAMP }

func (CPAMP) Probe(ctx context.Context, target Target, credential Credential) (domain.ProbeResult, error) {
	key, err := requiredCredential(credential, "admin_key", "CPAMP admin key")
	if err != nil {
		return domain.ProbeResult{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	started := time.Now()
	if _, err := client.get(ctx, "/health", nil); err != nil {
		return domain.ProbeResult{}, err
	}
	if _, err := client.get(ctx, "/status", managementHeaders(key)); err != nil {
		return domain.ProbeResult{}, err
	}
	// Dashboard summary collection is separate because it requires today_start_ms.
	return result(started, "", []string{"health", "collector_status", "dashboard_summary", "analytics", "usage"}), nil
}

type Sub2API struct{}

func (Sub2API) Kind() domain.PlatformKind { return domain.PlatformSub2API }

func (Sub2API) Probe(ctx context.Context, target Target, credential Credential) (domain.ProbeResult, error) {
	key, err := requiredCredential(credential, "api_key", "admin API key")
	if err != nil {
		return domain.ProbeResult{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	started := time.Now()
	if _, err := client.get(ctx, "/health", nil); err != nil {
		return domain.ProbeResult{}, err
	}
	publicSettings, publicErr := client.get(ctx, "/api/v1/settings/public", nil)
	version := ""
	if publicErr == nil {
		version = findString(publicSettings, "version")
	}
	headers := map[string]string{"x-api-key": key}
	compliance, err := client.get(ctx, "/api/v1/admin/compliance", headers)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	probe := result(started, version, []string{"health", "version", "compliance", "dashboard_snapshot", "accounts", "usage"})
	if required, ok := findBool(compliance, "required"); ok && required {
		probe.Status = domain.HealthDegraded
		probe.Message = "管理员凭证有效，但 Sub2API 尚未完成合规确认"
	}
	return probe, nil
}

type NewAPI struct{}

func (NewAPI) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (NewAPI) Probe(ctx context.Context, target Target, credential Credential) (domain.ProbeResult, error) {
	token, err := requiredCredential(credential, "access_token", "administrator access token")
	if err != nil {
		return domain.ProbeResult{}, err
	}
	userID, err := requiredCredential(credential, "user_id", "administrator user ID")
	if err != nil {
		return domain.ProbeResult{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	started := time.Now()
	headers := map[string]string{
		"Authorization": "Bearer " + token,
		"New-Api-User":  userID,
	}
	statusPayload, err := client.get(ctx, "/api/status", nil)
	if err != nil {
		return domain.ProbeResult{}, err
	}
	if _, err := client.get(ctx, "/api/status/test", headers); err != nil {
		if !IsStatus(err, http.StatusNotFound) {
			return domain.ProbeResult{}, err
		}
		values := url.Values{}
		now := time.Now().Unix()
		values.Set("start_timestamp", strconv.FormatInt(now-60, 10))
		values.Set("end_timestamp", strconv.FormatInt(now, 10))
		if _, fallbackErr := client.get(ctx, "/api/log/stat?"+values.Encode(), headers); fallbackErr != nil {
			return domain.ProbeResult{}, fallbackErr
		}
	}
	version := findString(statusPayload, "version")
	return result(started, version, []string{"health", "channels", "log_stats", "hourly_data", "data_flow"}), nil
}
