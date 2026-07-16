package domain

import (
	"sort"
	"strings"
	"time"
)

const (
	CapabilitySupported = "supported"
	CapabilityMissing   = "missing"
	CapabilityDenied    = "denied"
	CapabilityBlocked   = "blocked"
	CapabilityUnknown   = "unknown"
)

const (
	CapabilityAccessRead      = "read"
	CapabilityAccessWrite     = "write"
	CapabilityAccessReadWrite = "read_write"
	CapabilityAccessExecute   = "execute"
)

// InstanceCapability is the safe, operator-facing evidence for one platform
// feature. Endpoint values come from connector-owned allowlists only.
type InstanceCapability struct {
	InstanceID     string    `json:"instanceId,omitempty"`
	ID             string    `json:"id"`
	Label          string    `json:"label"`
	Category       string    `json:"category"`
	State          string    `json:"state"`
	Access         string    `json:"access"`
	Method         string    `json:"method,omitempty"`
	Endpoint       string    `json:"endpoint,omitempty"`
	MinimumVersion string    `json:"minimumVersion,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Evidence       string    `json:"evidence,omitempty"`
	ProbedAt       time.Time `json:"probedAt"`
}

func (capability InstanceCapability) Supported() bool {
	return capability.State == CapabilitySupported
}

// ProbeCapabilityRecords merges detailed discovery with legacy capability IDs
// so older connectors and test doubles remain compatible.
func ProbeCapabilityRecords(probe ProbeResult) []InstanceCapability {
	byID := make(map[string]InstanceCapability, len(probe.CapabilityMatrix)+len(probe.Capabilities))
	for _, capability := range probe.CapabilityMatrix {
		capability.ID = strings.TrimSpace(capability.ID)
		if capability.ID == "" {
			continue
		}
		if capability.State == "" {
			capability.State = CapabilityUnknown
		}
		if capability.ProbedAt.IsZero() {
			capability.ProbedAt = probe.CheckedAt
		}
		byID[capability.ID] = capability
	}
	for _, id := range probe.Capabilities {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if existing, ok := byID[id]; ok {
			if existing.State == "" {
				existing.State = CapabilitySupported
				byID[id] = existing
			}
			continue
		}
		byID[id] = InstanceCapability{
			ID:       id,
			Label:    id,
			Category: "platform",
			State:    CapabilitySupported,
			Access:   CapabilityAccessRead,
			Reason:   "基础连接探测已确认",
			Evidence: "connector probe",
			ProbedAt: probe.CheckedAt,
		}
	}
	result := make([]InstanceCapability, 0, len(byID))
	for _, capability := range byID {
		result = append(result, capability)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
