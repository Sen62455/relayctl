package domain

import "time"

const (
	TopologyRelationManages  = "manages"
	TopologyRelationRoutesTo = "routes_to"

	TopologyMetricObserved    = "observed"
	TopologyMetricEstimated   = "estimated"
	TopologyMetricPartial     = "partial"
	TopologyMetricUnavailable = "unavailable"
)

type TopologyRelation struct {
	ID                  string       `json:"id"`
	Type                string       `json:"type"`
	SourceInstanceID    string       `json:"sourceInstanceId"`
	SourceInstanceName  string       `json:"sourceInstanceName"`
	SourceKind          PlatformKind `json:"sourceKind"`
	SourceResourceID    string       `json:"sourceResourceId,omitempty"`
	SourceResourceName  string       `json:"sourceResourceName,omitempty"`
	SourceResourceKind  string       `json:"sourceResourceKind,omitempty"`
	TargetInstanceID    string       `json:"targetInstanceId"`
	TargetInstanceName  string       `json:"targetInstanceName"`
	TargetKind          PlatformKind `json:"targetKind"`
	Enabled             bool         `json:"enabled"`
	TrafficSharePercent float64      `json:"trafficSharePercent"`
	Notes               string       `json:"notes,omitempty"`
	CreatedAt           time.Time    `json:"createdAt"`
	UpdatedAt           time.Time    `json:"updatedAt"`
}

type TopologyFilter struct {
	From time.Time
	To   time.Time
}

type TopologyUsageSlice struct {
	InstanceID       string           `json:"instanceId"`
	ResourceID       string           `json:"resourceId,omitempty"`
	Layer            MeasurementLayer `json:"layer"`
	Metrics          UsageMetricSet   `json:"metrics"`
	AvailableMetrics []string         `json:"availableMetrics"`
	BucketCount      int              `json:"bucketCount"`
	LastBucketAt     *time.Time       `json:"lastBucketAt,omitempty"`
}

type TopologyCapacity struct {
	InstanceID           string              `json:"instanceId"`
	InstanceName         string              `json:"instanceName"`
	Kind                 PlatformKind        `json:"kind"`
	ResourceKinds        []string            `json:"resourceKinds"`
	TotalResources       int                 `json:"totalResources"`
	AvailableResources   int                 `json:"availableResources"`
	UnavailableResources int                 `json:"unavailableResources"`
	UnknownResources     int                 `json:"unknownResources"`
	AttentionResources   int                 `json:"attentionResources"`
	AvailabilityPercent  float64             `json:"availabilityPercent"`
	LoadPerAvailable     TopologyMetricValue `json:"loadPerAvailable"`
	Usage                UsageMetricSet      `json:"usage"`
	AvailableMetrics     []string            `json:"availableMetrics"`
	ResourceStreamState  string              `json:"resourceStreamState"`
	UsageStreamState     string              `json:"usageStreamState"`
	LastResourceSyncAt   *time.Time          `json:"lastResourceSyncAt,omitempty"`
	LastUsageSyncAt      *time.Time          `json:"lastUsageSyncAt,omitempty"`
}

type TopologySnapshot struct {
	Instances    []Instance               `json:"-"`
	Relations    []TopologyRelation       `json:"-"`
	EdgeChannels []ExternalResource       `json:"-"`
	Capacities   []TopologyCapacity       `json:"-"`
	Streams      []CollectionStreamStatus `json:"-"`
	Usage        []TopologyUsageSlice     `json:"-"`
}

type TopologyMetricValue struct {
	Value  float64 `json:"value"`
	Unit   string  `json:"unit"`
	State  string  `json:"state"`
	Detail string  `json:"detail,omitempty"`
}

type TopologyChainMetrics struct {
	EdgeRequests        TopologyMetricValue `json:"edgeRequests"`
	EntrySuccessRate    TopologyMetricValue `json:"entrySuccessRate"`
	UpstreamAttempts    TopologyMetricValue `json:"upstreamAttempts"`
	UpstreamSuccessRate TopologyMetricValue `json:"upstreamSuccessRate"`
	RetryAmplification  TopologyMetricValue `json:"retryAmplification"`
	EdgeCost            TopologyMetricValue `json:"edgeCost"`
	UpstreamCost        TopologyMetricValue `json:"upstreamCost"`
	CostDifference      TopologyMetricValue `json:"costDifference"`
}

type TopologyFault struct {
	ID         string `json:"id"`
	ChainID    string `json:"chainId,omitempty"`
	RelationID string `json:"relationId,omitempty"`
	Stage      string `json:"stage"`
	Severity   string `json:"severity"`
	Code       string `json:"code"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
}

type TopologyChain struct {
	ID             string               `json:"id"`
	Relation       TopologyRelation     `json:"relation"`
	Source         Instance             `json:"source"`
	SourceResource *ExternalResource    `json:"sourceResource,omitempty"`
	Target         Instance             `json:"target"`
	Status         string               `json:"status"`
	Metrics        TopologyChainMetrics `json:"metrics"`
	Capacity       TopologyCapacity     `json:"capacity"`
	Faults         []TopologyFault      `json:"faults"`
}

type TopologySummary struct {
	ConfiguredRoutes        int                 `json:"configuredRoutes"`
	ManagementLinks         int                 `json:"managementLinks"`
	HealthyRoutes           int                 `json:"healthyRoutes"`
	RiskRoutes              int                 `json:"riskRoutes"`
	BrokenRoutes            int                 `json:"brokenRoutes"`
	UnlinkedChannels        int                 `json:"unlinkedChannels"`
	AvailableCapacity       int                 `json:"availableCapacity"`
	TotalCapacity           int                 `json:"totalCapacity"`
	ExactAttributions       int                 `json:"exactAttributions"`
	EstimatedAttributions   int                 `json:"estimatedAttributions"`
	UnavailableAttributions int                 `json:"unavailableAttributions"`
	EdgeRequests            TopologyMetricValue `json:"edgeRequests"`
	UpstreamAttempts        TopologyMetricValue `json:"upstreamAttempts"`
	RetryAmplification      TopologyMetricValue `json:"retryAmplification"`
	CostDifference          TopologyMetricValue `json:"costDifference"`
}

type TopologyReport struct {
	GeneratedAt      time.Time          `json:"generatedAt"`
	From             time.Time          `json:"from"`
	To               time.Time          `json:"to"`
	Summary          TopologySummary    `json:"summary"`
	Instances        []Instance         `json:"instances"`
	Relations        []TopologyRelation `json:"relations"`
	ManagementLinks  []TopologyRelation `json:"managementLinks"`
	EdgeChannels     []ExternalResource `json:"edgeChannels"`
	UnlinkedChannels []ExternalResource `json:"unlinkedChannels"`
	Chains           []TopologyChain    `json:"chains"`
	Capacities       []TopologyCapacity `json:"capacities"`
	Faults           []TopologyFault    `json:"faults"`
}
