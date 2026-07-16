package domain

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	CollectionStreamHealth    = "health"
	CollectionStreamResources = "resources"
	CollectionStreamUsage     = "usage"
	CollectionStreamRequests  = "requests"
)

func CollectionStreamsFor(kind PlatformKind) []string {
	streams := []string{CollectionStreamHealth}
	if kind == PlatformCLIProxyAPI || kind == PlatformCPAMP || kind == PlatformSub2API || kind == PlatformNewAPI {
		streams = append(streams, CollectionStreamResources, CollectionStreamUsage)
	}
	if kind == PlatformCLIProxyAPI || kind == PlatformSub2API || kind == PlatformNewAPI {
		streams = append(streams, CollectionStreamRequests)
	}
	return streams
}

type CollectionJob struct {
	InstanceID             string          `json:"instanceId"`
	Stream                 string          `json:"stream"`
	ExpectedConfigRevision int64           `json:"expectedConfigRevision"`
	LeaseOwner             string          `json:"-"`
	LeaseUntil             time.Time       `json:"leaseUntil"`
	Cursor                 json.RawMessage `json:"-"`
	ETag                   string          `json:"-"`
}

type ExternalResource struct {
	ID          string             `json:"id"`
	InstanceID  string             `json:"instanceId"`
	Kind        string             `json:"kind"`
	ExternalID  string             `json:"externalId"`
	DisplayName string             `json:"displayName"`
	Status      string             `json:"status,omitempty"`
	Attributes  map[string]any     `json:"attributes"`
	FirstSeenAt time.Time          `json:"firstSeenAt"`
	LastSeenAt  time.Time          `json:"lastSeenAt"`
	DeletedAt   *time.Time         `json:"deletedAt,omitempty"`
	Assessment  ResourceAssessment `json:"assessment"`
}

type ResourceAssessment struct {
	Availability   string   `json:"availability"`
	NeedsAttention bool     `json:"needsAttention"`
	Stale          bool     `json:"stale"`
	Reasons        []string `json:"reasons"`
}

type ResourceCollection struct {
	Kind        string
	Kinds       []string
	Resources   []ExternalResource
	CollectedAt time.Time
	ETag        string
	NotModified bool
}

// ResourceKinds returns the resource kinds covered by this atomic snapshot.
// Kind remains supported for connectors that emit a single legacy kind.
func (c ResourceCollection) ResourceKinds() []string {
	values := c.Kinds
	if len(values) == 0 && c.Kind != "" {
		values = []string{c.Kind}
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

type UsageBucket struct {
	ID                int64            `json:"id,omitempty"`
	InstanceID        string           `json:"instanceId"`
	MeasurementLayer  MeasurementLayer `json:"measurementLayer"`
	SourceStream      string           `json:"sourceStream"`
	SourceKey         string           `json:"sourceKey"`
	BucketStart       time.Time        `json:"bucketStart"`
	BucketEnd         time.Time        `json:"bucketEnd"`
	Model             string           `json:"model,omitempty"`
	ResourceID        string           `json:"resourceId,omitempty"`
	Requests          int64            `json:"requests,omitempty"`
	Attempts          int64            `json:"attempts,omitempty"`
	Successes         int64            `json:"successes,omitempty"`
	Errors            int64            `json:"errors,omitempty"`
	InputTokens       int64            `json:"inputTokens,omitempty"`
	OutputTokens      int64            `json:"outputTokens,omitempty"`
	CachedTokens      int64            `json:"cachedTokens,omitempty"`
	TotalTokens       int64            `json:"totalTokens,omitempty"`
	TenantKey         string           `json:"tenantKey,omitempty"`
	CredentialKey     string           `json:"credentialKey,omitempty"`
	ChargeMicrounits  int64            `json:"chargeMicrounits,omitempty"`
	CostMicrounits    int64            `json:"costMicrounits,omitempty"`
	Currency          string           `json:"currency,omitempty"`
	SourceNativeUnits map[string]any   `json:"sourceNativeUnits"`
	AvailableMetrics  []string         `json:"availableMetrics"`
	QualityFlags      map[string]any   `json:"qualityFlags"`
	Dimensions        map[string]any   `json:"dimensions"`
	MergeMaxCounters  bool             `json:"-"`
}

type UsageCollection struct {
	Buckets        []UsageBucket
	SnapshotRanges []UsageSnapshotRange
	CollectedAt    time.Time
	ETag           string
	NotModified    bool
}

type UsageSnapshotRange struct {
	SourceStream string
	From         time.Time
	To           time.Time
}

type DataCollectionCompletion struct {
	Job            CollectionJob
	Worker         string
	StartedAt      time.Time
	FinishedAt     time.Time
	Resources      *ResourceCollection
	Usage          *UsageCollection
	Requests       *RequestCollection
	CollectorError string
	Canceled       bool
}

type ResourceFilter struct {
	InstanceID     string
	Kind           string
	Status         string
	Query          string
	Health         string
	Sort           string
	Direction      string
	IncludeDeleted bool
	Offset         int
	Limit          int
}

type ResourcePage struct {
	Items      []ExternalResource `json:"items"`
	Total      int                `json:"total"`
	Summary    ResourceSummary    `json:"summary"`
	Pagination Pagination         `json:"pagination"`
}

type ResourceSummary struct {
	Total       int `json:"total"`
	Available   int `json:"available"`
	Unavailable int `json:"unavailable"`
	Unknown     int `json:"unknown"`
	Attention   int `json:"attention"`
	Stale       int `json:"stale"`
	Retired     int `json:"retired"`
}

type Pagination struct {
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Total   int  `json:"total"`
	HasMore bool `json:"hasMore"`
}

type ResourceDetail struct {
	Resource         ExternalResource         `json:"resource"`
	Instance         Instance                 `json:"instance"`
	CollectionStream *CollectionStreamStatus  `json:"collectionStream,omitempty"`
	Actions          []ResourceAction         `json:"actions"`
	Forms            []ResourceFormDefinition `json:"forms"`
	Operations       []ManagementOperation    `json:"operations"`
}

type UsageFilter struct {
	InstanceID   string
	Layer        MeasurementLayer
	From         time.Time
	To           time.Time
	PreviousFrom time.Time
	PreviousTo   time.Time
}

type UsageLayerSummary struct {
	Layer          MeasurementLayer `json:"layer"`
	Requests       int64            `json:"requests"`
	Attempts       int64            `json:"attempts"`
	Successes      int64            `json:"successes"`
	Errors         int64            `json:"errors"`
	InputTokens    int64            `json:"inputTokens"`
	OutputTokens   int64            `json:"outputTokens"`
	CachedTokens   int64            `json:"cachedTokens"`
	TotalTokens    int64            `json:"totalTokens"`
	CostMicrounits int64            `json:"costMicrounits"`
	Currency       string           `json:"currency"`
}

type UsagePoint struct {
	Timestamp        time.Time `json:"timestamp"`
	EdgeRequests     int64     `json:"edgeRequests"`
	UpstreamAttempts int64     `json:"upstreamAttempts"`
	Errors           int64     `json:"errors"`
	InputTokens      int64     `json:"inputTokens"`
	OutputTokens     int64     `json:"outputTokens"`
	CachedTokens     int64     `json:"cachedTokens"`
	TotalTokens      int64     `json:"totalTokens"`
	CostMicrounits   int64     `json:"costMicrounits"`
}

type UsageReport struct {
	GeneratedAt       time.Time             `json:"generatedAt"`
	From              time.Time             `json:"from"`
	To                time.Time             `json:"to"`
	PreviousFrom      time.Time             `json:"previousFrom"`
	PreviousTo        time.Time             `json:"previousTo"`
	Summaries         []UsageLayerSummary   `json:"summaries"`
	PreviousSummaries []UsageLayerSummary   `json:"previousSummaries"`
	Points            []UsagePoint          `json:"points"`
	Sources           []UsageSourceSummary  `json:"sources"`
	MetricCoverage    []UsageMetricCoverage `json:"metricCoverage"`
}

type UsageMetricSet struct {
	Requests       int64 `json:"requests"`
	Attempts       int64 `json:"attempts"`
	Successes      int64 `json:"successes"`
	Errors         int64 `json:"errors"`
	InputTokens    int64 `json:"inputTokens"`
	OutputTokens   int64 `json:"outputTokens"`
	CachedTokens   int64 `json:"cachedTokens"`
	TotalTokens    int64 `json:"totalTokens"`
	CostMicrounits int64 `json:"costMicrounits"`
}

type UsageSourceSummary struct {
	InstanceID       string           `json:"instanceId"`
	InstanceName     string           `json:"instanceName"`
	Kind             PlatformKind     `json:"kind"`
	Layer            MeasurementLayer `json:"layer"`
	Current          UsageMetricSet   `json:"current"`
	Previous         UsageMetricSet   `json:"previous"`
	AvailableMetrics []string         `json:"availableMetrics"`
	QualityFlags     map[string]any   `json:"qualityFlags"`
	LastBucketAt     *time.Time       `json:"lastBucketAt,omitempty"`
	DataState        string           `json:"dataState"`
	CurrentBuckets   int              `json:"-"`
	PreviousBuckets  int              `json:"-"`
	MetricBuckets    map[string]int   `json:"-"`
	LastSuccessAt    *time.Time       `json:"-"`
	FailureCount     int              `json:"-"`
}

type UsageMetricCoverage struct {
	Layer            MeasurementLayer `json:"layer"`
	Metric           string           `json:"metric"`
	State            string           `json:"state"`
	AvailableBuckets int              `json:"availableBuckets"`
	TotalBuckets     int              `json:"totalBuckets"`
	AvailableSources int              `json:"availableSources"`
	TotalSources     int              `json:"totalSources"`
}

type UsageBreakdownFilter struct {
	InstanceID   string
	Layer        MeasurementLayer
	Dimension    string
	Metric       string
	From         time.Time
	To           time.Time
	PreviousFrom time.Time
	PreviousTo   time.Time
	Limit        int
}

type UsageBreakdownItem struct {
	Key              string         `json:"key"`
	Label            string         `json:"label"`
	InstanceID       string         `json:"instanceId"`
	InstanceName     string         `json:"instanceName"`
	Kind             PlatformKind   `json:"kind"`
	Current          UsageMetricSet `json:"current"`
	Previous         UsageMetricSet `json:"previous"`
	AvailableMetrics []string       `json:"availableMetrics"`
	CurrentBuckets   int            `json:"currentBuckets"`
	PreviousBuckets  int            `json:"previousBuckets"`
	DimensionValue   string         `json:"-"`
}

type UsageBreakdownReport struct {
	GeneratedAt      time.Time            `json:"generatedAt"`
	From             time.Time            `json:"from"`
	To               time.Time            `json:"to"`
	PreviousFrom     time.Time            `json:"previousFrom"`
	PreviousTo       time.Time            `json:"previousTo"`
	Dimension        string               `json:"dimension"`
	Metric           string               `json:"metric"`
	State            string               `json:"state"`
	AvailableMetrics []string             `json:"availableMetrics"`
	CurrentTotal     UsageMetricSet       `json:"currentTotal"`
	PreviousTotal    UsageMetricSet       `json:"previousTotal"`
	TotalItems       int                  `json:"totalItems"`
	Items            []UsageBreakdownItem `json:"items"`
}

type CollectionStreamFilter struct {
	InstanceID string
	Stream     string
}

type CollectionRunSummary struct {
	Status      string     `json:"status"`
	StartedAt   time.Time  `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	DurationMS  int64      `json:"durationMs,omitempty"`
	RowsWritten int        `json:"rowsWritten"`
	ErrorCode   string     `json:"errorCode,omitempty"`
}

type CollectionStreamStatus struct {
	InstanceID                string                `json:"instanceId"`
	InstanceName              string                `json:"instanceName"`
	Kind                      PlatformKind          `json:"kind"`
	Stream                    string                `json:"stream"`
	Enabled                   bool                  `json:"enabled"`
	State                     string                `json:"state"`
	LastSuccessAt             *time.Time            `json:"lastSuccessAt,omitempty"`
	NextRunAt                 time.Time             `json:"nextRunAt"`
	FailureCount              int                   `json:"failureCount"`
	LastErrorCode             string                `json:"lastErrorCode,omitempty"`
	LatestRun                 *CollectionRunSummary `json:"latestRun,omitempty"`
	InstanceEnabled           bool                  `json:"-"`
	LeaseActive               bool                  `json:"-"`
	CollectionIntervalSeconds int                   `json:"-"`
}

type SyncRequest struct {
	InstanceID  string    `json:"instanceId"`
	Streams     []string  `json:"streams"`
	ScheduledAt time.Time `json:"scheduledAt"`
}
