package connectors

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	requestCollectionPageSize     = 100
	requestCollectionMaxPages     = 100
	requestCollectionOverlap      = time.Minute
	sub2APIInitialTargetPages     = 25
	sub2APIMinimumInitialLookback = 15 * time.Minute
	cpaRequestLogLimit            = 1000
)

type requestCollectionCursor struct {
	LastOccurredAt time.Time `json:"lastOccurredAt,omitempty"`
	UpstreamCursor string    `json:"upstreamCursor,omitempty"`
}

type sub2APIOpsRequest struct {
	Kind       string    `json:"kind"`
	CreatedAt  time.Time `json:"created_at"`
	RequestID  string    `json:"request_id"`
	Platform   string    `json:"platform"`
	Model      string    `json:"model"`
	DurationMS *int64    `json:"duration_ms"`
	StatusCode *int      `json:"status_code"`
	ErrorID    *int64    `json:"error_id"`
	Phase      string    `json:"phase"`
	Severity   string    `json:"severity"`
	UserID     *int64    `json:"user_id"`
	APIKeyID   *int64    `json:"api_key_id"`
	AccountID  *int64    `json:"account_id"`
	GroupID    *int64    `json:"group_id"`
	Stream     bool      `json:"stream"`
}

func (Sub2API) CollectRequests(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	cursorJSON json.RawMessage,
) (domain.RequestCollection, error) {
	key, err := requiredCredential(credential, "api_key", "admin API key")
	if err != nil {
		return domain.RequestCollection{}, err
	}
	from, to, cursor, err := requestCollectionRange(from, to, cursorJSON)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	headers := map[string]string{"x-api-key": key}
	pageOne, err := fetchSub2APIOpsRequestPage(ctx, client, headers, from, to, 1)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	pages, err := sub2APIOpsPageCount(pageOne)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	lookbackTruncated := false
	if cursor.LastOccurredAt.IsZero() {
		for pages > sub2APIInitialTargetPages && to.Sub(from) > sub2APIMinimumInitialLookback {
			duration := to.Sub(from) / 2
			if duration < sub2APIMinimumInitialLookback {
				duration = sub2APIMinimumInitialLookback
			}
			from = to.Add(-duration)
			lookbackTruncated = true
			pageOne, err = fetchSub2APIOpsRequestPage(ctx, client, headers, from, to, 1)
			if err != nil {
				return domain.RequestCollection{}, err
			}
			pages, err = sub2APIOpsPageCount(pageOne)
			if err != nil {
				return domain.RequestCollection{}, err
			}
		}
	}
	if pages > requestCollectionMaxPages {
		return domain.RequestCollection{}, fmt.Errorf("Sub2API Ops requests response exceeded %d pages in the minimum safe lookback", requestCollectionMaxPages)
	}

	observations := make([]domain.RequestObservation, 0)
	for page := 1; page <= pages; page++ {
		payload := pageOne
		if page > 1 {
			payload, err = fetchSub2APIOpsRequestPage(ctx, client, headers, from, to, page)
			if err != nil {
				return domain.RequestCollection{}, err
			}
		}
		for _, item := range payload.Items {
			observation, normalizeErr := sub2APIOpsObservation(item)
			if normalizeErr != nil {
				return domain.RequestCollection{}, normalizeErr
			}
			if observation.OccurredAt.Before(from) || !observation.OccurredAt.Before(to) {
				continue
			}
			if lookbackTruncated {
				observation.Dimensions["initialLookbackTruncated"] = true
			}
			observations = append(observations, observation)
			if observation.OccurredAt.After(cursor.LastOccurredAt) {
				cursor.LastOccurredAt = observation.OccurredAt
			}
		}
	}
	return finishRequestCollection(observations, cursor, to, false)
}

func fetchSub2APIOpsRequestPage(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	from time.Time,
	to time.Time,
	page int,
) (sub2APIPaginated[sub2APIOpsRequest], error) {
	values := url.Values{}
	values.Set("page", strconv.Itoa(page))
	values.Set("page_size", strconv.Itoa(requestCollectionPageSize))
	values.Set("start_time", from.UTC().Format(time.RFC3339Nano))
	values.Set("end_time", to.UTC().Format(time.RFC3339Nano))
	values.Set("kind", "all")
	values.Set("sort", "created_at_desc")
	response, err := client.getSensitiveResponse(ctx, "/api/v1/admin/ops/requests?"+values.Encode(), headers)
	if err != nil {
		return sub2APIPaginated[sub2APIOpsRequest]{}, err
	}
	var payload sub2APIEnvelope[sub2APIPaginated[sub2APIOpsRequest]]
	decodeErr := json.Unmarshal(response.Body, &payload)
	clear(response.Body)
	if decodeErr != nil {
		return sub2APIPaginated[sub2APIOpsRequest]{}, errors.New("decode Sub2API Ops requests response")
	}
	if payload.Code != 0 {
		return sub2APIPaginated[sub2APIOpsRequest]{}, errors.New("Sub2API Ops requests API reported failure")
	}
	return payload.Data, nil
}

func sub2APIOpsPageCount(payload sub2APIPaginated[sub2APIOpsRequest]) (int, error) {
	if payload.Total < 0 || payload.PageSize < 0 || payload.Pages < 0 {
		return 0, errors.New("Sub2API Ops requests response contained invalid pagination")
	}
	if payload.Pages > 0 {
		return payload.Pages, nil
	}
	pageSize := payload.PageSize
	if pageSize == 0 {
		pageSize = requestCollectionPageSize
	}
	pages := payload.Total / int64(pageSize)
	if payload.Total%int64(pageSize) != 0 {
		pages++
	}
	if pages < 1 {
		pages = 1
	}
	if pages > int64(math.MaxInt) {
		return 0, errors.New("Sub2API Ops requests response contained invalid pagination")
	}
	return int(pages), nil
}

func sub2APIOpsObservation(item sub2APIOpsRequest) (domain.RequestObservation, error) {
	if item.CreatedAt.IsZero() {
		return domain.RequestObservation{}, errors.New("Sub2API Ops request contained an invalid timestamp")
	}
	if item.DurationMS != nil && *item.DurationMS < 0 {
		return domain.RequestObservation{}, errors.New("Sub2API Ops request contained an invalid duration")
	}
	kind := strings.ToLower(strings.TrimSpace(item.Kind))
	outcome := domain.RequestOutcomeUnknown
	status := 0
	if item.StatusCode != nil {
		status = *item.StatusCode
		if status < 100 || status > 599 {
			return domain.RequestObservation{}, errors.New("Sub2API Ops request contained an invalid status")
		}
	}
	switch kind {
	case "success":
		outcome = domain.RequestOutcomeSuccess
	case "error":
		outcome = domain.RequestOutcomeError
	default:
		return domain.RequestObservation{}, errors.New("Sub2API Ops request contained an invalid kind")
	}
	errorClass, confidence := classifyObservedRequestError(status, item.Phase, "", "")
	if outcome == domain.RequestOutcomeSuccess {
		errorClass = domain.ErrorClassNone
		confidence = domain.ConfidenceExact
	}
	requestFingerprint := fingerprintRequestID(item.RequestID)
	errorID := ""
	if item.ErrorID != nil && *item.ErrorID > 0 {
		errorID = strconv.FormatInt(*item.ErrorID, 10)
	}
	account := positiveInt64String(item.AccountID)
	group := positiveInt64String(item.GroupID)
	model, err := safeDimension(item.Model, 160)
	if err != nil {
		return domain.RequestObservation{}, errors.New("Sub2API Ops request contained an invalid model")
	}
	platform, err := safeDimension(strings.ToLower(item.Platform), 80)
	if err != nil {
		return domain.RequestObservation{}, errors.New("Sub2API Ops request contained an invalid platform")
	}
	phase := safeEnum(item.Phase, 64)
	sourceKey := requestSourceKey("sub2api", kind, errorID, item.RequestID, item.CreatedAt.UTC().Format(time.RFC3339Nano), model, account, group)
	return domain.RequestObservation{
		MeasurementLayer: domain.MeasurementUpstream,
		Source:           domain.RequestSourceSub2APIOps, SourceKey: sourceKey,
		OccurredAt: item.CreatedAt.UTC(), Outcome: outcome, StatusCode: status,
		ErrorClass: errorClass, ErrorCode: phase, ClassificationConfidence: confidence,
		LatencyMS: cloneInt64Pointer(item.DurationMS), Model: model, Account: account, Group: group,
		TenantKey: positiveInt64String(item.UserID), CredentialKey: positiveInt64String(item.APIKeyID),
		RequestFingerprint: requestFingerprint,
		Dimensions: map[string]any{
			"platform": platform, "stream": item.Stream, "requestIdAvailable": requestFingerprint != "",
			"sourceContract": "sub2api_ops_requests_v1",
		},
	}, nil
}

type newAPIRequestLog struct {
	ID                int64           `json:"id"`
	CreatedAt         int64           `json:"created_at"`
	Type              int             `json:"type"`
	ModelName         string          `json:"model_name"`
	PromptTokens      int64           `json:"prompt_tokens"`
	CompletionTokens  int64           `json:"completion_tokens"`
	UserID            int64           `json:"user_id"`
	TokenID           int64           `json:"token_id"`
	Quota             int64           `json:"quota"`
	UseTime           int64           `json:"use_time"`
	IsStream          bool            `json:"is_stream"`
	ChannelID         int64           `json:"channel"`
	Group             string          `json:"group"`
	RequestID         string          `json:"request_id"`
	UpstreamRequestID string          `json:"upstream_request_id"`
	Other             json.RawMessage `json:"other"`
}

type newAPILogOther struct {
	StatusCode int     `json:"status_code"`
	ErrorCode  string  `json:"error_code"`
	FRT        float64 `json:"frt"`
}

func decodeNewAPILogOther(raw json.RawMessage) (newAPILogOther, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte(`""`)) {
		return newAPILogOther{}, nil
	}
	if len(trimmed) > 64*1024 {
		return newAPILogOther{}, errors.New("NewAPI request log safe timing fields are too large")
	}

	payload := trimmed
	if trimmed[0] == '"' {
		var encoded string
		if err := json.Unmarshal(trimmed, &encoded); err != nil {
			return newAPILogOther{}, errors.New("decode NewAPI request log safe timing fields")
		}
		payload = []byte(strings.TrimSpace(encoded))
		defer clear(payload)
		if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
			return newAPILogOther{}, nil
		}
	}

	var other newAPILogOther
	if err := json.Unmarshal(payload, &other); err != nil {
		return newAPILogOther{}, errors.New("decode NewAPI request log safe timing fields")
	}
	return other, nil
}

func (NewAPI) CollectRequests(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	cursorJSON json.RawMessage,
) (domain.RequestCollection, error) {
	headers, err := newAPIManagementHeaders(credential)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	from, to, cursor, err := requestCollectionRange(from, to, cursorJSON)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	quotaPerUnit := float64(0)
	if status, available, statusErr := getNewAPIQuotaStatus(ctx, client); statusErr != nil {
		return domain.RequestCollection{}, statusErr
	} else if available {
		quotaPerUnit = status.QuotaPerUnit
	}
	observations := make([]domain.RequestObservation, 0)
	for _, logType := range []int{2, 5} {
		pages := 1
		for page := 1; page <= pages; page++ {
			values := url.Values{}
			values.Set("p", strconv.Itoa(page))
			values.Set("page_size", strconv.Itoa(requestCollectionPageSize))
			values.Set("type", strconv.Itoa(logType))
			values.Set("start_timestamp", strconv.FormatInt(from.UTC().Unix(), 10))
			values.Set("end_timestamp", strconv.FormatInt(to.UTC().Unix(), 10))
			response, requestErr := client.getSensitiveResponse(ctx, "/api/log/?"+values.Encode(), headers)
			if requestErr != nil {
				return domain.RequestCollection{}, requestErr
			}
			var payload newAPIEnvelope[newAPIPage[newAPIRequestLog]]
			decodeErr := json.Unmarshal(response.Body, &payload)
			clear(response.Body)
			if decodeErr != nil {
				return domain.RequestCollection{}, errors.New("decode NewAPI request logs response")
			}
			if !payload.Success {
				return domain.RequestCollection{}, errors.New("NewAPI request logs API reported failure")
			}
			if page == 1 {
				pageSize := payload.Data.PageSize
				if pageSize <= 0 {
					pageSize = requestCollectionPageSize
				}
				pages = max((payload.Data.Total+pageSize-1)/pageSize, 1)
				if pages > requestCollectionMaxPages {
					return domain.RequestCollection{}, fmt.Errorf("NewAPI request logs response exceeded %d pages for type %d", requestCollectionMaxPages, logType)
				}
			}
			for index := range payload.Data.Items {
				observation, normalizeErr := newAPIObservation(payload.Data.Items[index], logType, quotaPerUnit)
				clear(payload.Data.Items[index].Other)
				payload.Data.Items[index].Other = nil
				if normalizeErr != nil {
					return domain.RequestCollection{}, normalizeErr
				}
				if observation.OccurredAt.Before(from) || observation.OccurredAt.After(to) {
					continue
				}
				observations = append(observations, observation)
				if observation.OccurredAt.After(cursor.LastOccurredAt) {
					cursor.LastOccurredAt = observation.OccurredAt
				}
			}
		}
	}
	return finishRequestCollection(observations, cursor, to, false)
}

func newAPIObservation(item newAPIRequestLog, expectedType int, quotaPerUnit float64) (domain.RequestObservation, error) {
	if item.Type != expectedType || (item.Type != 2 && item.Type != 5) {
		return domain.RequestObservation{}, errors.New("NewAPI request logs response contained an unexpected log type")
	}
	if item.CreatedAt <= 0 || item.UseTime < 0 || item.PromptTokens < 0 || item.CompletionTokens < 0 ||
		item.ChannelID < 0 || item.UserID < 0 || item.TokenID < 0 || item.Quota < 0 {
		return domain.RequestObservation{}, errors.New("NewAPI request log contained an invalid counter")
	}
	other, err := decodeNewAPILogOther(item.Other)
	if err != nil {
		return domain.RequestObservation{}, err
	}
	if other.StatusCode != 0 && (other.StatusCode < 100 || other.StatusCode > 599) {
		return domain.RequestObservation{}, errors.New("NewAPI request log contained an invalid status")
	}
	if math.IsNaN(other.FRT) || math.IsInf(other.FRT, 0) || other.FRT < 0 || other.FRT > float64(math.MaxInt64) {
		return domain.RequestObservation{}, errors.New("NewAPI request log contained an invalid first response time")
	}
	model, err := safeDimension(item.ModelName, 160)
	if err != nil {
		return domain.RequestObservation{}, errors.New("NewAPI request log contained an invalid model")
	}
	group, err := safeDimension(item.Group, 128)
	if err != nil {
		return domain.RequestObservation{}, errors.New("NewAPI request log contained an invalid group")
	}
	outcome := domain.RequestOutcomeSuccess
	status := http.StatusOK
	errorClass := domain.ErrorClassNone
	confidence := domain.ConfidenceExact
	errorCode := safeEnum(other.ErrorCode, 96)
	if item.Type == 5 {
		outcome = domain.RequestOutcomeError
		status = other.StatusCode
		errorClass, confidence = classifyObservedRequestError(status, "", errorCode, "")
	}
	if item.UseTime > math.MaxInt64/1000 {
		return domain.RequestObservation{}, errors.New("NewAPI request log contained an invalid duration")
	}
	latencyMS := item.UseTime * 1000
	var ttftMS *int64
	if other.FRT > 0 {
		value := int64(math.Round(other.FRT))
		ttftMS = &value
	}
	requestFingerprint := fingerprintRequestID(item.RequestID)
	upstreamFingerprint := fingerprintRequestID(item.UpstreamRequestID)
	channel := ""
	if item.ChannelID > 0 {
		channel = strconv.FormatInt(item.ChannelID, 10)
	}
	var chargeMicrounits *int64
	if quotaPerUnit > 0 {
		charge, chargeErr := newAPIQuotaToMicrounits(item.Quota, quotaPerUnit)
		if chargeErr != nil {
			return domain.RequestObservation{}, chargeErr
		}
		chargeMicrounits = &charge
	}
	sourceKey := requestSourceKey(
		"newapi", strconv.Itoa(item.Type), strconv.FormatInt(item.ID, 10), item.RequestID,
		item.UpstreamRequestID, strconv.FormatInt(item.CreatedAt, 10), model, channel,
	)
	return domain.RequestObservation{
		MeasurementLayer: domain.MeasurementEdge,
		Source:           domain.RequestSourceNewAPILogs, SourceKey: sourceKey,
		OccurredAt: time.Unix(item.CreatedAt, 0).UTC(), Outcome: outcome, StatusCode: status,
		ErrorClass: errorClass, ErrorCode: errorCode, ClassificationConfidence: confidence,
		LatencyMS: &latencyMS, TTFTMS: ttftMS, Model: model, Channel: channel, Group: group,
		TenantKey: positiveInt64Value(item.UserID), CredentialKey: positiveInt64Value(item.TokenID),
		ChargeMicrounits: chargeMicrounits, Currency: map[bool]string{true: "USD"}[chargeMicrounits != nil],
		RequestFingerprint: requestFingerprint, UpstreamFingerprint: upstreamFingerprint,
		InputTokens: item.PromptTokens, OutputTokens: item.CompletionTokens,
		Dimensions: map[string]any{
			"stream": item.IsStream, "requestIdAvailable": requestFingerprint != "",
			"upstreamRequestIdAvailable": upstreamFingerprint != "", "sourceContract": "newapi_log_v1",
		},
	}, nil
}

func positiveInt64Value(value int64) string {
	if value <= 0 {
		return ""
	}
	return strconv.FormatInt(value, 10)
}

type cpaSafeLogsResponse struct {
	Lines           []string `json:"lines"`
	LineCount       int      `json:"line-count"`
	LatestTimestamp int64    `json:"latest-timestamp"`
	NextCursor      string   `json:"next-cursor"`
	CursorReset     bool     `json:"cursor-reset"`
}

var cpaSafeRequestLine = regexp.MustCompile(`^\[(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})\] \[([0-9a-fA-F]{8})\] \[(?:info |warn |error)\](?: \[[^\]\r\n]{1,96}:\d{1,8}\])? +([1-5]\d{2}) \| +([0-9A-Za-z.µ]+) \| +[^|\r\n]{1,64} \| +(GET|POST|PUT|PATCH|DELETE) +"/(?:v1(?:beta)?|openai/v1|backend-api)/[^"\r\n]{0,512}"(?: \[credits\])?(?: \| [^\r\n]{0,1000})?$`)

func (CLIProxyAPI) CollectRequests(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	cursorJSON json.RawMessage,
) (domain.RequestCollection, error) {
	key, err := requiredCredential(credential, "management_key", "management key")
	if err != nil {
		return domain.RequestCollection{}, err
	}
	from, to, cursor, err := requestCollectionRange(from, to, cursorJSON)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.RequestCollection{}, err
	}
	values := url.Values{}
	values.Set("limit", strconv.Itoa(cpaRequestLogLimit))
	if cursor.UpstreamCursor != "" {
		values.Set("cursor", cursor.UpstreamCursor)
	}
	response, err := client.getSensitiveResponse(ctx, "/v0/management/logs?"+values.Encode(), managementHeaders(key))
	if err != nil {
		return domain.RequestCollection{}, err
	}
	var payload cpaSafeLogsResponse
	decodeErr := json.Unmarshal(response.Body, &payload)
	clear(response.Body)
	if decodeErr != nil {
		return domain.RequestCollection{}, errors.New("decode CLIProxyAPI safe logs response")
	}
	if len(payload.Lines) > cpaRequestLogLimit {
		return domain.RequestCollection{}, errors.New("CLIProxyAPI safe logs response exceeded the requested line limit")
	}
	observations := make([]domain.RequestObservation, 0, len(payload.Lines))
	for index := range payload.Lines {
		line := payload.Lines[index]
		observation, ok := parseCPASafeRequestLine(line)
		payload.Lines[index] = ""
		line = ""
		if !ok || observation.OccurredAt.Before(from) || observation.OccurredAt.After(to) {
			continue
		}
		observations = append(observations, observation)
		if observation.OccurredAt.After(cursor.LastOccurredAt) {
			cursor.LastOccurredAt = observation.OccurredAt
		}
	}
	payload.Lines = nil
	cursor.UpstreamCursor = boundedOpaqueCursor(payload.NextCursor)
	return finishRequestCollection(observations, cursor, to, payload.CursorReset)
}

func parseCPASafeRequestLine(line string) (domain.RequestObservation, bool) {
	if len(line) > 2048 {
		return domain.RequestObservation{}, false
	}
	matches := cpaSafeRequestLine.FindStringSubmatch(line)
	if len(matches) != 6 {
		return domain.RequestObservation{}, false
	}
	occurredAt, err := time.ParseInLocation("2006-01-02 15:04:05", matches[1], time.Local)
	if err != nil {
		return domain.RequestObservation{}, false
	}
	status, err := strconv.Atoi(matches[3])
	if err != nil {
		return domain.RequestObservation{}, false
	}
	duration, err := time.ParseDuration(strings.ReplaceAll(matches[4], "µ", "u"))
	if err != nil || duration < 0 {
		return domain.RequestObservation{}, false
	}
	latencyMS := duration.Milliseconds()
	if latencyMS == 0 && duration > 0 {
		latencyMS = 1
	}
	outcome := domain.RequestOutcomeSuccess
	errorClass := domain.ErrorClassNone
	confidence := domain.ConfidenceExact
	if status >= 400 {
		outcome = domain.RequestOutcomeError
		errorClass, confidence = classifyObservedRequestError(status, "", "", "")
	}
	requestFingerprint := fingerprintRequestID(matches[2])
	sourceKey := requestSourceKey("cpa", matches[1], matches[2], matches[3], matches[4])
	return domain.RequestObservation{
		MeasurementLayer: domain.MeasurementUpstream,
		Source:           domain.RequestSourceCPALogs, SourceKey: sourceKey,
		OccurredAt: occurredAt.UTC(), Outcome: outcome, StatusCode: status,
		ErrorClass: errorClass, ClassificationConfidence: confidence,
		LatencyMS: &latencyMS, RequestFingerprint: requestFingerprint,
		Dimensions: map[string]any{
			"safeSummary": true, "rawLogStored": false, "pathStored": false,
			"modelAvailable": false, "channelAvailable": false,
			"timestampTimezone": "relayctl_local", "sourceContract": "cliproxyapi_gin_summary_v1",
		},
	}, true
}

func requestCollectionRange(from, to time.Time, cursorJSON json.RawMessage) (time.Time, time.Time, requestCollectionCursor, error) {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return time.Time{}, time.Time{}, requestCollectionCursor{}, errors.New("request collection range is invalid")
	}
	cursor := requestCollectionCursor{}
	if len(bytes.TrimSpace(cursorJSON)) > 0 && string(bytes.TrimSpace(cursorJSON)) != "{}" {
		if err := json.Unmarshal(cursorJSON, &cursor); err != nil {
			return time.Time{}, time.Time{}, requestCollectionCursor{}, errors.New("request collection cursor is invalid")
		}
	}
	from = from.UTC()
	to = to.UTC()
	if !cursor.LastOccurredAt.IsZero() {
		cursorFrom := cursor.LastOccurredAt.UTC().Add(-requestCollectionOverlap)
		if cursorFrom.After(from) {
			from = cursorFrom
		}
	}
	return from, to, cursor, nil
}

func finishRequestCollection(observations []domain.RequestObservation, cursor requestCollectionCursor, collectedAt time.Time, reset bool) (domain.RequestCollection, error) {
	sort.Slice(observations, func(i, j int) bool {
		if observations[i].OccurredAt.Equal(observations[j].OccurredAt) {
			return observations[i].SourceKey < observations[j].SourceKey
		}
		return observations[i].OccurredAt.Before(observations[j].OccurredAt)
	})
	cursorJSON, err := json.Marshal(cursor)
	if err != nil {
		return domain.RequestCollection{}, errors.New("encode request collection cursor")
	}
	return domain.RequestCollection{
		Observations: observations, CollectedAt: collectedAt.UTC(), Cursor: cursorJSON, CursorReset: reset,
	}, nil
}

func classifyObservedRequestError(status int, phase, errorCode, owner string) (string, string) {
	phase = strings.ToLower(strings.TrimSpace(phase))
	errorCode = strings.ToLower(strings.TrimSpace(errorCode))
	owner = strings.ToLower(strings.TrimSpace(owner))
	combined := phase + " " + errorCode + " " + owner
	switch {
	case containsAny(combined, "quota", "insufficient_balance", "insufficient_user", "credit", "billing", "budget"):
		return domain.ErrorClassQuota, domain.ConfidenceHigh
	case status == http.StatusTooManyRequests || containsAny(combined, "rate_limit", "ratelimit", "too_many_requests", "overload"):
		return domain.ErrorClassRateLimit, domain.ConfidenceExact
	case containsAny(combined, "model_not_found", "invalid_model", "unsupported_model", "model_unavailable"):
		return domain.ErrorClassModel, domain.ConfidenceHigh
	case phase == "account_auth" || containsAny(combined, "account_auth", "account_disabled", "credential", "upstream_key", "provider_auth"):
		return domain.ErrorClassAccount, domain.ConfidenceHigh
	case phase == "routing" || containsAny(combined, "no_available_channel", "channel_disabled", "channel_not_found", "route"):
		return domain.ErrorClassChannel, domain.ConfidenceHigh
	case phase == "upstream" || phase == "network" || owner == "provider" || containsAny(combined, "upstream", "provider", "network", "timeout", "connection"):
		return domain.ErrorClassUpstream, domain.ConfidenceHigh
	case containsAny(combined, "invalid_request", "bad_request", "invalid_api_key", "auth", "parameter", "context_length"):
		return domain.ErrorClassClient, domain.ConfidenceHigh
	case status >= 500:
		return domain.ErrorClassUpstream, domain.ConfidenceMedium
	case status >= 400 && status < 500:
		return domain.ErrorClassClient, domain.ConfidenceMedium
	default:
		return domain.ErrorClassUnknown, domain.ConfidenceLow
	}
}

func fingerprintRequestID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 256 || !safeIdentifier(value) {
		return ""
	}
	sum := sha256.Sum256([]byte("relayctl:request-id:v1\x00" + value))
	return hex.EncodeToString(sum[:])
}

func requestSourceKey(parts ...string) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte("relayctl:request-source:v1"))
	for _, part := range parts {
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write([]byte(part))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func safeDimension(value string, maxRunes int) (string, error) {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) > maxRunes {
		return "", errors.New("dimension is too long")
	}
	for _, current := range value {
		if unicode.IsControl(current) {
			return "", errors.New("dimension contains a control character")
		}
	}
	return value, nil
}

func safeEnum(value string, maxRunes int) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || utf8.RuneCountInString(value) > maxRunes {
		return ""
	}
	for _, current := range value {
		if !((current >= 'a' && current <= 'z') || (current >= '0' && current <= '9') || current == '_' || current == '-' || current == '.' || current == ':') {
			return ""
		}
	}
	return value
}

func safeIdentifier(value string) bool {
	for _, current := range value {
		if unicode.IsControl(current) || unicode.IsSpace(current) {
			return false
		}
	}
	return true
}

func positiveInt64String(value *int64) string {
	if value == nil || *value <= 0 {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

func cloneInt64Pointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

func boundedOpaqueCursor(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 8192 {
		return ""
	}
	for _, current := range value {
		if unicode.IsControl(current) || unicode.IsSpace(current) {
			return ""
		}
	}
	return value
}
