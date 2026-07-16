package domain

import "time"

type PlatformKind string

const (
	PlatformCLIProxyAPI PlatformKind = "cliproxyapi"
	PlatformCPAMP       PlatformKind = "cpamp"
	PlatformSub2API     PlatformKind = "sub2api"
	PlatformNewAPI      PlatformKind = "newapi"
)

func (k PlatformKind) Valid() bool {
	switch k {
	case PlatformCLIProxyAPI, PlatformCPAMP, PlatformSub2API, PlatformNewAPI:
		return true
	default:
		return false
	}
}

type HealthStatus string

const (
	HealthUnknown  HealthStatus = "unknown"
	HealthHealthy  HealthStatus = "healthy"
	HealthDegraded HealthStatus = "degraded"
	HealthDown     HealthStatus = "down"
)

type MeasurementLayer string

const (
	MeasurementEdge     MeasurementLayer = "edge"
	MeasurementUpstream MeasurementLayer = "upstream"
)

func MeasurementLayerFor(kind PlatformKind) MeasurementLayer {
	if kind == PlatformNewAPI {
		return MeasurementEdge
	}
	return MeasurementUpstream
}

type Instance struct {
	ID                   string           `json:"id"`
	Kind                 PlatformKind     `json:"kind"`
	MeasurementLayer     MeasurementLayer `json:"measurementLayer"`
	Name                 string           `json:"name"`
	BaseURL              string           `json:"baseUrl"`
	Enabled              bool             `json:"enabled"`
	VerifyTLS            bool             `json:"verifyTls"`
	TimeoutMS            int              `json:"timeoutMs"`
	CollectionIntervalS  int              `json:"collectionIntervalSeconds"`
	Status               HealthStatus     `json:"status"`
	LatencyMS            int64            `json:"latencyMs,omitempty"`
	Version              string           `json:"version,omitempty"`
	LastSeenAt           *time.Time       `json:"lastSeenAt,omitempty"`
	LastError            string           `json:"lastError,omitempty"`
	Capabilities         []string         `json:"capabilities"`
	CredentialConfigured bool             `json:"credentialConfigured"`
	ConfigRevision       int64            `json:"configRevision"`
	CreatedAt            time.Time        `json:"createdAt"`
	UpdatedAt            time.Time        `json:"updatedAt"`
}

type EncryptedCredential struct {
	Ciphertext []byte
	DataNonce  []byte
	WrappedKey []byte
	WrapNonce  []byte
	KeyVersion int
}

type ProbeResult struct {
	Status           HealthStatus         `json:"status"`
	LatencyMS        int64                `json:"latencyMs"`
	Version          string               `json:"version,omitempty"`
	Message          string               `json:"message"`
	Capabilities     []string             `json:"capabilities"`
	CapabilityMatrix []InstanceCapability `json:"capabilityMatrix"`
	CheckedAt        time.Time            `json:"checkedAt"`
}

type ProbeRecord struct {
	InstanceID             string
	ExpectedConfigRevision int64
	Stream                 string
	StartedAt              time.Time
	Probe                  ProbeResult
}

type HealthCheckJob = CollectionJob

type HealthCheckCompletion struct {
	Job            HealthCheckJob
	Worker         string
	StartedAt      time.Time
	FinishedAt     time.Time
	Probe          ProbeResult
	CollectorError string
	Canceled       bool
}

type DashboardMetric struct {
	Label     string  `json:"label"`
	Value     float64 `json:"value"`
	Unit      string  `json:"unit"`
	Delta     float64 `json:"delta,omitempty"`
	Layer     string  `json:"layer,omitempty"`
	Precision int     `json:"precision,omitempty"`
}

type TimeseriesPoint struct {
	Timestamp        time.Time `json:"timestamp"`
	EdgeRequests     int64     `json:"edgeRequests"`
	UpstreamAttempts int64     `json:"upstreamAttempts"`
	Errors           int64     `json:"errors"`
}

type DashboardOverview struct {
	GeneratedAt       time.Time            `json:"generatedAt"`
	DemoMode          bool                 `json:"demoMode"`
	Summary           DashboardSummary     `json:"summary"`
	AlertSummary      AlertIncidentSummary `json:"alertSummary"`
	Metrics           []DashboardMetric    `json:"metrics"`
	Timeseries        []TimeseriesPoint    `json:"timeseries"`
	Instances         []Instance           `json:"instances"`
	Incidents         []AlertIncident      `json:"incidents"`
	RiskResources     []ResourceRiskGroup  `json:"riskResources"`
	TopologyRelations []TopologyRelation   `json:"topologyRelations"`
}

type DashboardSummary struct {
	Overall  HealthStatus `json:"overall"`
	Total    int          `json:"total"`
	Healthy  int          `json:"healthy"`
	Degraded int          `json:"degraded"`
	Down     int          `json:"down"`
}

type ProviderDefinition struct {
	Kind             PlatformKind `json:"kind"`
	Label            string       `json:"label"`
	Description      string       `json:"description"`
	CredentialFields []string     `json:"credentialFields"`
	Capabilities     []string     `json:"capabilities"`
}
