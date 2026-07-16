package connectors

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	cpaRecentRequestBucketDuration = 10 * time.Minute
	cpaRecentRequestBucketCount    = 20
	cpaMaxAuthFiles                = 10_000
	cpaMaxClientKeys               = 10_000
	cpaMaxClientKeyBytes           = 8 * 1024
	cpaMaxAPIKeyEntries            = 20_000
	cpaMaxPlugins                  = 1_000
	cpaAPIKeyUsageSource           = "cliproxyapi_api_key_usage"
)

type cpaConfigValueKind uint8

const (
	cpaConfigBool cpaConfigValueKind = iota
	cpaConfigInteger
	cpaConfigString
)

type cpaConfigField struct {
	Path        string
	ResponseKey string
	Attribute   string
	ValueKind   cpaConfigValueKind
}

var cpaSafeConfigFields = []cpaConfigField{
	{Path: "/v0/management/usage-statistics-enabled", ResponseKey: "usage-statistics-enabled", Attribute: "usageStatisticsEnabled", ValueKind: cpaConfigBool},
	{Path: "/v0/management/request-retry", ResponseKey: "request-retry", Attribute: "requestRetry", ValueKind: cpaConfigInteger},
	{Path: "/v0/management/max-retry-interval", ResponseKey: "max-retry-interval", Attribute: "maxRetryIntervalSeconds", ValueKind: cpaConfigInteger},
	{Path: "/v0/management/force-model-prefix", ResponseKey: "force-model-prefix", Attribute: "forceModelPrefix", ValueKind: cpaConfigBool},
	{Path: "/v0/management/ws-auth", ResponseKey: "ws-auth", Attribute: "websocketAuth", ValueKind: cpaConfigBool},
	{Path: "/v0/management/routing/strategy", ResponseKey: "strategy", Attribute: "routingStrategy", ValueKind: cpaConfigString},
	{Path: "/v0/management/quota-exceeded/switch-project", ResponseKey: "switch-project", Attribute: "quotaSwitchProject", ValueKind: cpaConfigBool},
	{Path: "/v0/management/quota-exceeded/switch-preview-model", ResponseKey: "switch-preview-model", Attribute: "quotaSwitchPreviewModel", ValueKind: cpaConfigBool},
}

type cpaRecentRequestBucket struct {
	Time    string `json:"time"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
}

type cpaAuthFilesPayload struct {
	Files []cpaAuthFile `json:"files"`
}

type cpaAuthFile struct {
	ID             string                   `json:"id"`
	AuthIndex      string                   `json:"auth_index"`
	Name           string                   `json:"name"`
	Type           string                   `json:"type"`
	Provider       string                   `json:"provider"`
	Status         string                   `json:"status"`
	Disabled       bool                     `json:"disabled"`
	Unavailable    bool                     `json:"unavailable"`
	RuntimeOnly    bool                     `json:"runtime_only"`
	Source         string                   `json:"source"`
	Size           int64                    `json:"size"`
	Success        int64                    `json:"success"`
	Failed         int64                    `json:"failed"`
	RecentRequests []cpaRecentRequestBucket `json:"recent_requests"`
	Email          string                   `json:"email"`
	ProjectID      string                   `json:"project_id"`
	AccountType    string                   `json:"account_type"`
	CreatedAt      *time.Time               `json:"created_at"`
	UpdatedAt      *time.Time               `json:"updated_at"`
	ModifiedAt     *time.Time               `json:"modtime"`
	LastRefresh    *time.Time               `json:"last_refresh"`
	NextRetryAfter *time.Time               `json:"next_retry_after"`
	Priority       *int                     `json:"priority"`
	Websockets     *bool                    `json:"websockets"`
	PluginVirtual  bool                     `json:"plugin_virtual"`
}

type cpaAPIKeyUsageEntry struct {
	Success        int64                    `json:"success"`
	Failed         int64                    `json:"failed"`
	RecentRequests []cpaRecentRequestBucket `json:"recent_requests"`
}

type cpaAPIKeysPayload struct {
	APIKeys []string `json:"api-keys"`
}

type cpaConfigPayload struct {
	UsageStatisticsEnabled  *bool   `json:"usage-statistics-enabled"`
	RequestRetry            *int64  `json:"request-retry"`
	MaxRetryInterval        *int64  `json:"max-retry-interval"`
	ForceModelPrefix        *bool   `json:"force-model-prefix"`
	WebsocketAuth           *bool   `json:"ws-auth"`
	RoutingStrategy         *string `json:"strategy"`
	QuotaSwitchProject      *bool   `json:"switch-project"`
	QuotaSwitchPreviewModel *bool   `json:"switch-preview-model"`
}

type cpaPluginsPayload struct {
	PluginsEnabled bool        `json:"plugins_enabled"`
	Plugins        []cpaPlugin `json:"plugins"`
}

type cpaPlugin struct {
	ID               string            `json:"id"`
	Configured       bool              `json:"configured"`
	Registered       bool              `json:"registered"`
	Enabled          bool              `json:"enabled"`
	EffectiveEnabled bool              `json:"effective_enabled"`
	SupportsOAuth    bool              `json:"supports_oauth"`
	OAuthProvider    string            `json:"oauth_provider"`
	Menus            []cpaPluginMenu   `json:"menus"`
	Metadata         cpaPluginMetadata `json:"metadata"`
}

type cpaPluginMenu struct {
	Path string `json:"path"`
	Menu string `json:"menu"`
}

type cpaPluginMetadata struct {
	Name             string `json:"name"`
	Version          string `json:"version"`
	Author           string `json:"author"`
	GitHubRepository string `json:"github_repository"`
}

func (CLIProxyAPI) CollectResources(
	ctx context.Context,
	target Target,
	credential Credential,
	previousETag string,
) (domain.ResourceCollection, error) {
	key, err := requiredCredential(credential, "management_key", "management key")
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	headers := managementHeaders(key)
	response, err := client.getSensitiveResponse(ctx, "/v0/management/auth-files", headers)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	defer clear(response.Body)
	collectedAt := cpaResponseTime(response.Header, time.Now().UTC())
	if response.StatusCode == http.StatusNotModified {
		return domain.ResourceCollection{}, errors.New("CLIProxyAPI auth-files unexpectedly returned not modified")
	}

	var payload cpaAuthFilesPayload
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return domain.ResourceCollection{}, errors.New("decode CLIProxyAPI auth-files response")
	}
	if len(payload.Files) > cpaMaxAuthFiles {
		return domain.ResourceCollection{}, errors.New("CLIProxyAPI auth-files response contained too many entries")
	}
	fileNameCounts := make(map[string]int, len(payload.Files))
	for _, authFile := range payload.Files {
		if name := strings.ToLower(strings.TrimSpace(authFile.Name)); name != "" {
			fileNameCounts[name]++
		}
	}
	resources := make([]domain.ExternalResource, 0, len(payload.Files)+1)
	for _, authFile := range payload.Files {
		name := strings.ToLower(strings.TrimSpace(authFile.Name))
		pluginVirtual := authFile.PluginVirtual || (name != "" && fileNameCounts[name] > 1)
		resource, err := cpaAuthFileResource(authFile, key, collectedAt, pluginVirtual)
		if err != nil {
			return domain.ResourceCollection{}, err
		}
		resources = append(resources, resource)
	}
	kinds := []string{"auth_file"}
	clientKeys, clientKeysSupported, err := cpaCollectClientKeys(ctx, client, headers, key, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	if clientKeysSupported {
		kinds = append(kinds, "client_key")
		resources = append(resources, clientKeys...)
	}
	configResource, configSupported, err := cpaCollectConfig(ctx, client, headers, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	if configSupported {
		configResource.Attributes["clientKeyManagementAvailable"] = clientKeysSupported
		kinds = append(kinds, "cli_config")
		resources = append(resources, configResource)
	}
	plugins, pluginsSupported, err := cpaCollectPlugins(ctx, client, headers, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	if pluginsSupported {
		kinds = append(kinds, "plugin")
		resources = append(resources, plugins...)
	}
	sort.Slice(resources, func(i, j int) bool {
		if resources[i].Kind != resources[j].Kind {
			return resources[i].Kind < resources[j].Kind
		}
		if resources[i].DisplayName == resources[j].DisplayName {
			return resources[i].ExternalID < resources[j].ExternalID
		}
		return resources[i].DisplayName < resources[j].DisplayName
	})
	return domain.ResourceCollection{
		Kinds:       kinds,
		Resources:   resources,
		CollectedAt: collectedAt,
	}, nil
}

func cpaCollectPlugins(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	collectedAt time.Time,
) ([]domain.ExternalResource, bool, error) {
	response, err := client.getSensitiveResponse(ctx, "/v0/management/plugins", headers)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer clear(response.Body)
	var payload cpaPluginsPayload
	if err := json.Unmarshal(response.Body, &payload); err != nil || payload.Plugins == nil {
		return nil, false, errors.New("decode CLIProxyAPI plugins response")
	}
	if len(payload.Plugins) > cpaMaxPlugins {
		return nil, false, errors.New("CLIProxyAPI plugins response contained too many entries")
	}
	resources := make([]domain.ExternalResource, 0, len(payload.Plugins))
	seen := make(map[string]struct{}, len(payload.Plugins))
	for _, plugin := range payload.Plugins {
		id := strings.TrimSpace(plugin.ID)
		if id == "" || len(id) > 160 || !utf8.ValidString(id) {
			return nil, false, errors.New("CLIProxyAPI plugins response contained an invalid plugin ID")
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		name := strings.TrimSpace(plugin.Metadata.Name)
		if name == "" {
			name = id
		}
		name = truncate(name, 160)
		status := "discovered"
		switch {
		case plugin.EffectiveEnabled:
			status = "active"
		case plugin.Configured || plugin.Registered:
			status = "inactive"
		}
		cpamp := cpaPluginIsCPAMP(plugin)
		attributes := map[string]any{
			"pluginId": id, "configured": plugin.Configured, "registered": plugin.Registered,
			"enabled": plugin.Enabled, "effectiveEnabled": plugin.EffectiveEnabled,
			"pluginsEnabled": payload.PluginsEnabled, "supportsOAuth": plugin.SupportsOAuth,
			"recognizedCPAMP": cpamp, "parentKind": string(domain.PlatformCLIProxyAPI),
		}
		if value := strings.TrimSpace(plugin.Metadata.Version); value != "" {
			attributes["version"] = truncate(value, 80)
		}
		if value := strings.TrimSpace(plugin.Metadata.Author); value != "" {
			attributes["author"] = truncate(value, 120)
		}
		if value := strings.TrimSpace(plugin.Metadata.GitHubRepository); value != "" {
			attributes["repository"] = truncate(value, 240)
		}
		if value := strings.TrimSpace(plugin.OAuthProvider); value != "" {
			attributes["oauthProvider"] = truncate(value, 80)
		}
		resources = append(resources, domain.ExternalResource{
			Kind: "plugin", ExternalID: id, DisplayName: name, Status: status,
			Attributes: attributes, LastSeenAt: collectedAt,
		})
	}
	return resources, true, nil
}

func cpaPluginIsCPAMP(plugin cpaPlugin) bool {
	values := []string{plugin.ID, plugin.Metadata.Name, plugin.Metadata.GitHubRepository}
	for _, menu := range plugin.Menus {
		values = append(values, menu.Path, menu.Menu)
	}
	normalized := strings.ToLower(strings.Join(values, " "))
	normalized = strings.NewReplacer("_", "-", " ", "-", "/", "-").Replace(normalized)
	return strings.Contains(normalized, "cpamp") ||
		strings.Contains(normalized, "cpa-manager-plus") ||
		strings.Contains(normalized, "cpamanagerplus")
}

func cpaCollectClientKeys(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	secret string,
	collectedAt time.Time,
) ([]domain.ExternalResource, bool, error) {
	response, err := client.getSensitiveResponse(ctx, "/v0/management/api-keys", headers)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer clear(response.Body)
	if response.StatusCode == http.StatusNotModified {
		return nil, false, errors.New("CLIProxyAPI api-keys unexpectedly returned not modified")
	}

	var payload cpaAPIKeysPayload
	if err := json.Unmarshal(response.Body, &payload); err != nil || payload.APIKeys == nil {
		return nil, false, errors.New("decode CLIProxyAPI api-keys response")
	}
	defer func() {
		for index := range payload.APIKeys {
			payload.APIKeys[index] = ""
		}
	}()
	if len(payload.APIKeys) > cpaMaxClientKeys {
		return nil, false, errors.New("CLIProxyAPI api-keys response contained too many entries")
	}

	resources := make([]domain.ExternalResource, 0, len(payload.APIKeys))
	seen := make(map[string]struct{}, len(payload.APIKeys))
	for index := range payload.APIKeys {
		clientKey := payload.APIKeys[index]
		if strings.TrimSpace(clientKey) == "" || len(clientKey) > cpaMaxClientKeyBytes {
			return nil, false, errors.New("CLIProxyAPI api-keys response contained an invalid key")
		}
		fingerprint := cpaFingerprintParts(secret, "client-key", clientKey)
		displayName := cpaClientKeyDisplayName(clientKey)
		clientKey = ""
		payload.APIKeys[index] = ""
		if _, exists := seen[fingerprint]; exists {
			continue
		}
		seen[fingerprint] = struct{}{}
		resources = append(resources, domain.ExternalResource{
			Kind:        "client_key",
			ExternalID:  fingerprint,
			DisplayName: displayName,
			Status:      "active",
			Attributes:  map[string]any{"masked": true},
			LastSeenAt:  collectedAt,
		})
	}
	return resources, true, nil
}

func cpaCollectConfig(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	collectedAt time.Time,
) (domain.ExternalResource, bool, error) {
	attributes := make(map[string]any, len(cpaSafeConfigFields)+1)
	availableFields := make([]string, 0, len(cpaSafeConfigFields))
	for _, field := range cpaSafeConfigFields {
		response, err := client.getSensitiveResponse(ctx, field.Path, headers)
		if err != nil {
			if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
				continue
			}
			return domain.ExternalResource{}, false, err
		}
		value, decodeErr := cpaDecodeConfigField(response.Body, field)
		clear(response.Body)
		if decodeErr != nil {
			return domain.ExternalResource{}, false, decodeErr
		}
		attributes[field.Attribute] = value
		availableFields = append(availableFields, field.Attribute)
	}
	if len(availableFields) == 0 {
		return domain.ExternalResource{}, false, nil
	}
	sort.Strings(availableFields)
	attributes["availableFields"] = availableFields
	return domain.ExternalResource{
		Kind:        "cli_config",
		ExternalID:  "configuration",
		DisplayName: "CLIProxyAPI configuration",
		Status:      "active",
		Attributes:  attributes,
		LastSeenAt:  collectedAt,
	}, true, nil
}

func cpaDecodeConfigField(body []byte, field cpaConfigField) (any, error) {
	var payload cpaConfigPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("decode CLIProxyAPI configuration response")
	}
	switch field.ResponseKey {
	case "usage-statistics-enabled":
		if field.ValueKind == cpaConfigBool && payload.UsageStatisticsEnabled != nil {
			return *payload.UsageStatisticsEnabled, nil
		}
	case "request-retry":
		if field.ValueKind == cpaConfigInteger && payload.RequestRetry != nil && *payload.RequestRetry >= 0 {
			return *payload.RequestRetry, nil
		}
	case "max-retry-interval":
		if field.ValueKind == cpaConfigInteger && payload.MaxRetryInterval != nil && *payload.MaxRetryInterval >= 0 {
			return *payload.MaxRetryInterval, nil
		}
	case "force-model-prefix":
		if field.ValueKind == cpaConfigBool && payload.ForceModelPrefix != nil {
			return *payload.ForceModelPrefix, nil
		}
	case "ws-auth":
		if field.ValueKind == cpaConfigBool && payload.WebsocketAuth != nil {
			return *payload.WebsocketAuth, nil
		}
	case "strategy":
		if field.ValueKind == cpaConfigString && payload.RoutingStrategy != nil {
			value := strings.TrimSpace(*payload.RoutingStrategy)
			if value != "" && utf8.RuneCountInString(value) <= 80 {
				return value, nil
			}
		}
	case "switch-project":
		if field.ValueKind == cpaConfigBool && payload.QuotaSwitchProject != nil {
			return *payload.QuotaSwitchProject, nil
		}
	case "switch-preview-model":
		if field.ValueKind == cpaConfigBool && payload.QuotaSwitchPreviewModel != nil {
			return *payload.QuotaSwitchPreviewModel, nil
		}
	}
	return nil, errors.New("decode CLIProxyAPI configuration response")
}

func cpaClientKeyDisplayName(value string) string {
	if len(value) >= 8 {
		suffix := value[len(value)-4:]
		safe := true
		for index := 0; index < len(suffix); index++ {
			character := suffix[index]
			if (character < 'a' || character > 'z') &&
				(character < 'A' || character > 'Z') &&
				(character < '0' || character > '9') && character != '-' && character != '_' {
				safe = false
				break
			}
		}
		if safe {
			return "Client key ****" + suffix
		}
	}
	return "Client key ****"
}

func (CLIProxyAPI) CollectUsage(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	previousETag string,
) (domain.UsageCollection, error) {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return domain.UsageCollection{}, errors.New("CLIProxyAPI usage range is invalid")
	}
	key, err := requiredCredential(credential, "management_key", "management key")
	if err != nil {
		return domain.UsageCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	headers := managementHeaders(key)
	if strings.TrimSpace(previousETag) != "" {
		headers["If-None-Match"] = previousETag
	}
	response, err := client.getSensitiveResponse(ctx, "/v0/management/api-key-usage", headers)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	defer clear(response.Body)
	collectedAt := cpaResponseTime(response.Header, time.Now().UTC())
	if response.StatusCode == http.StatusNotModified {
		return domain.UsageCollection{
			CollectedAt: collectedAt,
			ETag:        previousETag,
			NotModified: true,
		}, nil
	}
	buckets, err := decodeCPAAPIKeyUsage(response.Body, key, collectedAt, from.UTC(), to.UTC())
	if err != nil {
		return domain.UsageCollection{}, err
	}
	return domain.UsageCollection{
		Buckets:     buckets,
		CollectedAt: collectedAt,
		ETag:        strings.TrimSpace(response.Header.Get("ETag")),
	}, nil
}

func cpaAuthFileResource(authFile cpaAuthFile, secret string, collectedAt time.Time, pluginVirtual bool) (domain.ExternalResource, error) {
	identity := firstNonEmpty(authFile.ID, authFile.AuthIndex, authFile.Name)
	if identity == "" {
		return domain.ExternalResource{}, errors.New("CLIProxyAPI auth-files response contained an entry without identity")
	}
	if authFile.Size < 0 || authFile.Success < 0 || authFile.Failed < 0 {
		return domain.ExternalResource{}, errors.New("CLIProxyAPI auth-files response contained an invalid counter")
	}
	recentSuccess, recentFailed, err := cpaRecentRequestTotals(authFile.RecentRequests)
	if err != nil {
		return domain.ExternalResource{}, err
	}
	providerRaw := firstNonEmpty(authFile.Provider, authFile.Type)
	fingerprint := cpaFingerprintParts(secret, "auth-file", providerRaw, identity)
	provider := cpaBoundedLower(providerRaw, 80)
	if provider == "" {
		provider = "unknown"
	}
	accountType := cpaBoundedLower(authFile.AccountType, 48)
	email := cpaBoundedText(authFile.Email, 160)
	projectID := cpaBoundedText(authFile.ProjectID, 160)
	status := cpaAuthFileStatus(authFile)
	available := status == "active" || status == "refreshing"
	attributes := map[string]any{
		"provider":      provider,
		"available":     available,
		"disabled":      authFile.Disabled,
		"unavailable":   authFile.Unavailable,
		"runtimeOnly":   authFile.RuntimeOnly,
		"pluginVirtual": pluginVirtual,
		"source":        cpaAuthSource(authFile.Source),
		"success":       authFile.Success,
		"failed":        authFile.Failed,
		"recentSuccess": recentSuccess,
		"recentFailed":  recentFailed,
		"windowMinutes": int64(len(authFile.RecentRequests)) * 10,
	}
	if accountType != "" {
		attributes["accountType"] = accountType
	}
	if email != "" {
		attributes["email"] = email
	}
	if projectID != "" {
		attributes["projectId"] = projectID
	}
	if authFile.Size > 0 {
		attributes["sizeBytes"] = authFile.Size
	}
	if authFile.Priority != nil {
		attributes["priority"] = *authFile.Priority
	}
	if authFile.Websockets != nil {
		attributes["websockets"] = *authFile.Websockets
	}
	setTimeAttribute(attributes, "createdAt", authFile.CreatedAt)
	setTimeAttribute(attributes, "updatedAt", firstNonNilTime(authFile.UpdatedAt, authFile.ModifiedAt))
	setTimeAttribute(attributes, "lastRefreshAt", authFile.LastRefresh)
	setTimeAttribute(attributes, "nextRetryAfter", authFile.NextRetryAfter)
	return domain.ExternalResource{
		Kind:        "auth_file",
		ExternalID:  fingerprint,
		DisplayName: cpaAuthFileDisplayName(provider, email, projectID, fingerprint),
		Status:      status,
		Attributes:  attributes,
		LastSeenAt:  collectedAt,
	}, nil
}

func decodeCPAAPIKeyUsage(
	body []byte,
	secret string,
	observedAt time.Time,
	from time.Time,
	to time.Time,
) ([]domain.UsageBucket, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("decode CLIProxyAPI api-key-usage response")
	}
	anchor := observedAt.UTC().Truncate(cpaRecentRequestBucketDuration)
	buckets := make([]domain.UsageBucket, 0)
	entryCount := 0
	for decoder.More() {
		providerToken, err := decoder.Token()
		if err != nil {
			return nil, errors.New("decode CLIProxyAPI api-key-usage provider")
		}
		providerRaw, ok := providerToken.(string)
		if !ok {
			return nil, errors.New("decode CLIProxyAPI api-key-usage provider")
		}
		provider := cpaBoundedLower(providerRaw, 80)
		if provider == "" {
			provider = "unknown"
		}
		providerStart, err := decoder.Token()
		if err != nil || providerStart != json.Delim('{') {
			return nil, errors.New("decode CLIProxyAPI api-key-usage provider entries")
		}
		for decoder.More() {
			entryCount++
			if entryCount > cpaMaxAPIKeyEntries {
				return nil, errors.New("CLIProxyAPI api-key-usage response contained too many entries")
			}
			compositeToken, err := decoder.Token()
			if err != nil {
				return nil, errors.New("decode CLIProxyAPI api-key-usage identity")
			}
			compositeKey, ok := compositeToken.(string)
			if !ok {
				return nil, errors.New("decode CLIProxyAPI api-key-usage identity")
			}
			separator := strings.IndexByte(compositeKey, '|')
			if separator < 0 || strings.TrimSpace(compositeKey[separator+1:]) == "" {
				return nil, errors.New("CLIProxyAPI api-key-usage response contained an invalid identity")
			}
			fingerprint := cpaFingerprintParts(secret, "api-key-usage", providerRaw, compositeKey)
			upstreamHost := cpaUpstreamHost(compositeKey[:separator])
			compositeKey = ""
			compositeToken = nil
			var entry cpaAPIKeyUsageEntry
			if err := decoder.Decode(&entry); err != nil {
				return nil, errors.New("decode CLIProxyAPI api-key-usage entry")
			}
			if entry.Success < 0 || entry.Failed < 0 {
				return nil, errors.New("CLIProxyAPI api-key-usage response contained an invalid counter")
			}
			if len(entry.RecentRequests) != cpaRecentRequestBucketCount {
				return nil, errors.New("CLIProxyAPI api-key-usage response contained an unexpected bucket count")
			}
			for index, recent := range entry.RecentRequests {
				attempts, err := cpaAttempts(recent.Success, recent.Failed)
				if err != nil {
					return nil, err
				}
				if attempts == 0 {
					continue
				}
				bucketStart := anchor.Add(time.Duration(index-(cpaRecentRequestBucketCount-1)) * cpaRecentRequestBucketDuration)
				bucketEnd := bucketStart.Add(cpaRecentRequestBucketDuration)
				if !bucketEnd.After(from) || !bucketStart.Before(to) {
					continue
				}
				dimensions := map[string]any{
					"provider":          provider,
					"apiKeyFingerprint": fingerprint[:16],
					"granularity":       "10m",
					"windowMinutes":     cpaRecentRequestBucketCount * 10,
				}
				if upstreamHost != "" {
					dimensions["upstreamHost"] = upstreamHost
				}
				buckets = append(buckets, domain.UsageBucket{
					MeasurementLayer:  domain.MeasurementUpstream,
					SourceStream:      cpaAPIKeyUsageSource,
					SourceKey:         fingerprint + ":" + strconv.FormatInt(bucketStart.Unix(), 10),
					BucketStart:       bucketStart,
					BucketEnd:         bucketEnd,
					Attempts:          attempts,
					Successes:         recent.Success,
					Errors:            recent.Failed,
					SourceNativeUnits: map[string]any{},
					AvailableMetrics:  []string{"attempts", "successes", "errors"},
					QualityFlags: map[string]any{
						"processLocalCounters":           true,
						"processRestartMayUndercount":    true,
						"timestampsInferredFromPosition": true,
						"tokensUnavailable":              true,
						"costUnavailable":                true,
					},
					Dimensions:       dimensions,
					MergeMaxCounters: true,
				})
			}
		}
		providerEnd, err := decoder.Token()
		if err != nil || providerEnd != json.Delim('}') {
			return nil, errors.New("decode CLIProxyAPI api-key-usage provider entries")
		}
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') {
		return nil, errors.New("decode CLIProxyAPI api-key-usage response")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode CLIProxyAPI api-key-usage response")
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].BucketStart.Equal(buckets[j].BucketStart) {
			return buckets[i].SourceKey < buckets[j].SourceKey
		}
		return buckets[i].BucketStart.Before(buckets[j].BucketStart)
	})
	return buckets, nil
}

func cpaRecentRequestTotals(buckets []cpaRecentRequestBucket) (int64, int64, error) {
	if len(buckets) > 100 {
		return 0, 0, errors.New("CLIProxyAPI auth-files response contained too many request buckets")
	}
	var success int64
	var failed int64
	for _, bucket := range buckets {
		var err error
		if success, err = cpaAddCounter(success, bucket.Success); err != nil {
			return 0, 0, err
		}
		if failed, err = cpaAddCounter(failed, bucket.Failed); err != nil {
			return 0, 0, err
		}
	}
	return success, failed, nil
}

func cpaAttempts(success, failed int64) (int64, error) {
	return cpaAddCounter(success, failed)
}

func cpaAddCounter(current, value int64) (int64, error) {
	if current < 0 || value < 0 || current > math.MaxInt64-value {
		return 0, errors.New("CLIProxyAPI response contained an invalid counter")
	}
	return current + value, nil
}

func cpaFingerprintParts(secret, namespace string, values ...string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(namespace))
	for _, value := range values {
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(value))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func cpaAuthFileStatus(authFile cpaAuthFile) string {
	if authFile.Disabled {
		return "disabled"
	}
	if authFile.Unavailable {
		return "unavailable"
	}
	switch cpaBoundedLower(authFile.Status, 32) {
	case "active", "pending", "refreshing", "error", "disabled":
		return cpaBoundedLower(authFile.Status, 32)
	default:
		return "unknown"
	}
}

func cpaAuthSource(value string) string {
	switch cpaBoundedLower(value, 16) {
	case "file":
		return "file"
	case "memory":
		return "memory"
	default:
		return "unknown"
	}
}

func cpaAuthFileDisplayName(provider, email, projectID, fingerprint string) string {
	parts := make([]string, 0, 2)
	if email != "" {
		parts = append(parts, email)
	}
	if projectID != "" {
		parts = append(parts, projectID)
	}
	if len(parts) > 0 {
		return strings.Join(parts, " / ")
	}
	return provider + " credential " + fingerprint[:8]
}

func cpaResponseTime(headers http.Header, fallback time.Time) time.Time {
	if parsed, err := http.ParseTime(strings.TrimSpace(headers.Get("Date"))); err == nil {
		return parsed.UTC()
	}
	return fallback.UTC()
}

func cpaUpstreamHost(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if port := parsed.Port(); port != "" {
		host += ":" + port
	}
	return cpaBoundedText(host, 255)
}

func cpaBoundedLower(value string, limit int) string {
	return strings.ToLower(cpaBoundedText(value, limit))
}

func cpaBoundedText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func firstNonNilTime(values ...*time.Time) *time.Time {
	for _, value := range values {
		if value != nil && !value.IsZero() {
			return value
		}
	}
	return nil
}
