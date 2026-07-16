package domain

import "time"

type DiagnosticSummary struct {
	Instances               int `json:"instances"`
	CriticalFindings        int `json:"criticalFindings"`
	WarningFindings         int `json:"warningFindings"`
	UnsupportedCapabilities int `json:"unsupportedCapabilities"`
	Plugins                 int `json:"plugins"`
	CPAMPPlugins            int `json:"cpampPlugins"`
}

type DiagnosticFinding struct {
	Severity       string `json:"severity"`
	Code           string `json:"code"`
	Title          string `json:"title"`
	Detail         string `json:"detail"`
	Recommendation string `json:"recommendation,omitempty"`
	Stream         string `json:"stream,omitempty"`
}

type DiagnosticCheck struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

type CPAUsageDiagnostic struct {
	State   string            `json:"state"`
	Summary string            `json:"summary"`
	Checks  []DiagnosticCheck `json:"checks"`
}

type InstanceDiagnostic struct {
	Instance        Instance                 `json:"instance"`
	Capabilities    []InstanceCapability     `json:"capabilities"`
	Streams         []CollectionStreamStatus `json:"streams"`
	Findings        []DiagnosticFinding      `json:"findings"`
	Plugins         []ExternalResource       `json:"plugins"`
	ManagementLinks []TopologyRelation       `json:"managementLinks"`
	CPAUsage        *CPAUsageDiagnostic      `json:"cpaUsage,omitempty"`
}

type DiagnosticsReport struct {
	GeneratedAt time.Time            `json:"generatedAt"`
	Summary     DiagnosticSummary    `json:"summary"`
	Instances   []InstanceDiagnostic `json:"instances"`
}

type CPAMPLinkRequest struct {
	Mode                      string `json:"mode"`
	InstanceID                string `json:"instanceId,omitempty"`
	Name                      string `json:"name,omitempty"`
	BaseURL                   string `json:"baseUrl,omitempty"`
	AdminKey                  string `json:"adminKey,omitempty"`
	VerifyTLS                 *bool  `json:"verifyTls,omitempty"`
	TimeoutMS                 int    `json:"timeoutMs,omitempty"`
	CollectionIntervalSeconds int    `json:"collectionIntervalSeconds,omitempty"`
}

type CPAMPLinkResult struct {
	Plugin        ExternalResource `json:"plugin"`
	CPAInstance   Instance         `json:"cpaInstance"`
	CPAMPInstance Instance         `json:"cpampInstance"`
	Relation      TopologyRelation `json:"relation"`
	Created       bool             `json:"created"`
}
