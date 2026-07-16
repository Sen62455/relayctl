package connectors

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	sub2APITenantTrendLimit     = 1000
	sub2APITenantBreakdownLimit = 200
)

type sub2APIUserTrendPayload struct {
	Trend []sub2APIUserTrendPoint `json:"trend"`
}

type sub2APIUserTrendPoint struct {
	Date       string  `json:"date"`
	UserID     int64   `json:"user_id"`
	Requests   int64   `json:"requests"`
	Tokens     int64   `json:"tokens"`
	Cost       float64 `json:"cost"`
	ActualCost float64 `json:"actual_cost"`
}

type sub2APIUserBreakdownPayload struct {
	Users []sub2APIUserBreakdown `json:"users"`
}

type sub2APIUserBreakdown struct {
	UserID       int64   `json:"user_id"`
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CacheTokens  int64   `json:"cache_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	Cost         float64 `json:"cost"`
	ActualCost   float64 `json:"actual_cost"`
	AccountCost  float64 `json:"account_cost"`
}

func collectSub2APITenantUsage(
	ctx context.Context,
	client *remoteClient,
	key string,
	from time.Time,
	to time.Time,
) ([]domain.UsageBucket, []domain.UsageSnapshotRange, error) {
	headers := map[string]string{"x-api-key": key}
	buckets := make([]domain.UsageBucket, 0)
	ranges := make([]domain.UsageSnapshotRange, 0, 2)

	daily, available, err := collectSub2APITenantDailyUsage(ctx, client, headers, from, to)
	if err != nil {
		return nil, nil, err
	}
	if available {
		buckets = append(buckets, daily...)
		ranges = append(ranges, domain.UsageSnapshotRange{
			SourceStream: domain.TenantSourceDaily,
			From:         from.UTC(),
			To:           to.UTC(),
		})
	}

	margin, available, err := collectSub2APITenantMarginUsage(ctx, client, headers, from, to)
	if err != nil {
		return nil, nil, err
	}
	if available {
		buckets = append(buckets, margin...)
		ranges = append(ranges, domain.UsageSnapshotRange{
			SourceStream: domain.TenantSourceMarginWindow,
			From:         from.UTC(),
			To:           to.UTC(),
		})
	}
	return buckets, ranges, nil
}

func collectSub2APITenantDailyUsage(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	from time.Time,
	to time.Time,
) ([]domain.UsageBucket, bool, error) {
	values := sub2APITenantUsageQuery(from, to)
	values.Set("granularity", "day")
	values.Set("limit", strconv.Itoa(sub2APITenantTrendLimit))
	var payload sub2APIEnvelope[sub2APIUserTrendPayload]
	available, err := decodeSub2APISensitive(
		ctx, client, "/api/v1/admin/dashboard/users-trend?"+values.Encode(), headers, &payload,
	)
	if err != nil || !available {
		return nil, available, err
	}
	if payload.Code != 0 {
		return nil, false, errors.New("Sub2API users trend API reported failure")
	}
	buckets := make([]domain.UsageBucket, 0, len(payload.Data.Trend))
	for _, point := range payload.Data.Trend {
		if point.UserID <= 0 || point.Requests < 0 || point.Tokens < 0 {
			return nil, false, errors.New("Sub2API users trend response contained invalid counters")
		}
		day, err := time.Parse("2006-01-02", strings.TrimSpace(point.Date))
		if err != nil {
			return nil, false, errors.New("Sub2API users trend response contained an invalid date")
		}
		charge, err := toMicrounits(point.ActualCost)
		if err != nil {
			return nil, false, errors.New("Sub2API users trend response contained an invalid actual cost")
		}
		standardCost, err := toMicrounits(point.Cost)
		if err != nil {
			return nil, false, errors.New("Sub2API users trend response contained an invalid standard cost")
		}
		userID := strconv.FormatInt(point.UserID, 10)
		buckets = append(buckets, domain.UsageBucket{
			MeasurementLayer: domain.MeasurementUpstream,
			SourceStream:     domain.TenantSourceDaily,
			SourceKey:        point.Date + ":" + userID,
			BucketStart:      day.UTC(),
			BucketEnd:        day.UTC().Add(24 * time.Hour),
			TenantKey:        userID,
			Requests:         point.Requests,
			TotalTokens:      point.Tokens,
			ChargeMicrounits: charge,
			Currency:         "USD",
			SourceNativeUnits: map[string]any{
				"standardCostMicrounits": standardCost,
				"actualCostContract":     "user_deduction_usd",
			},
			AvailableMetrics: []string{"requests", "total_tokens", "charge_microunits"},
			QualityFlags: map[string]any{
				"topNLimit": sub2APITenantTrendLimit,
			},
			Dimensions: map[string]any{"provider": "sub2api", "granularity": "day"},
		})
	}
	return buckets, true, nil
}

func collectSub2APITenantMarginUsage(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	from time.Time,
	to time.Time,
) ([]domain.UsageBucket, bool, error) {
	values := sub2APITenantUsageQuery(from, to)
	values.Set("limit", strconv.Itoa(sub2APITenantBreakdownLimit))
	values.Set("sort_by", "actual_cost")
	var payload sub2APIEnvelope[sub2APIUserBreakdownPayload]
	available, err := decodeSub2APISensitive(
		ctx, client, "/api/v1/admin/dashboard/user-breakdown?"+values.Encode(), headers, &payload,
	)
	if err != nil || !available {
		return nil, available, err
	}
	if payload.Code != 0 {
		return nil, false, errors.New("Sub2API user breakdown API reported failure")
	}
	buckets := make([]domain.UsageBucket, 0, len(payload.Data.Users))
	windowKey := from.UTC().Format(time.RFC3339) + ":" + to.UTC().Format(time.RFC3339)
	for _, item := range payload.Data.Users {
		if item.UserID <= 0 || item.Requests < 0 || item.InputTokens < 0 || item.OutputTokens < 0 ||
			item.CacheTokens < 0 || item.TotalTokens < 0 {
			return nil, false, errors.New("Sub2API user breakdown response contained invalid counters")
		}
		charge, err := toMicrounits(item.ActualCost)
		if err != nil {
			return nil, false, errors.New("Sub2API user breakdown response contained an invalid actual cost")
		}
		cost, err := toMicrounits(item.AccountCost)
		if err != nil {
			return nil, false, errors.New("Sub2API user breakdown response contained an invalid account cost")
		}
		standardCost, err := toMicrounits(item.Cost)
		if err != nil {
			return nil, false, errors.New("Sub2API user breakdown response contained an invalid standard cost")
		}
		userID := strconv.FormatInt(item.UserID, 10)
		buckets = append(buckets, domain.UsageBucket{
			MeasurementLayer: domain.MeasurementUpstream,
			SourceStream:     domain.TenantSourceMarginWindow,
			SourceKey:        userID + ":" + windowKey,
			BucketStart:      from.UTC(),
			BucketEnd:        to.UTC(),
			TenantKey:        userID,
			Requests:         item.Requests,
			InputTokens:      item.InputTokens,
			OutputTokens:     item.OutputTokens,
			CachedTokens:     item.CacheTokens,
			TotalTokens:      item.TotalTokens,
			ChargeMicrounits: charge,
			CostMicrounits:   cost,
			Currency:         "USD",
			SourceNativeUnits: map[string]any{
				"standardCostMicrounits": standardCost,
				"revenueContract":        "actual_cost",
				"costContract":           "account_cost",
			},
			AvailableMetrics: []string{
				"requests", "input_tokens", "output_tokens", "cached_tokens", "total_tokens",
				"charge_microunits", "cost_microunits",
			},
			QualityFlags: map[string]any{
				"aggregateWindow": true,
				"topNLimit":       sub2APITenantBreakdownLimit,
				"coverage":        "partial_top_n",
			},
			Dimensions: map[string]any{"provider": "sub2api", "granularity": "window"},
		})
	}
	return buckets, true, nil
}

func sub2APITenantUsageQuery(from, to time.Time) url.Values {
	values := url.Values{}
	values.Set("start_date", from.UTC().Format("2006-01-02"))
	values.Set("end_date", to.UTC().Add(-24*time.Hour).Format("2006-01-02"))
	values.Set("timezone", "UTC")
	return values
}

func validateSub2APITenantUsageRange(from, to time.Time) error {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return fmt.Errorf("Sub2API tenant usage range is invalid")
	}
	return nil
}
