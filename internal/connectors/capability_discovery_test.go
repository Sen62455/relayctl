package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestNewAPICapabilityDiscoveryUsesReadOnlyProbesAndDerivesWrites(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("capability discovery sent mutating method %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case "/api/channel/":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"items": []any{}}})
		case "/api/group/":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
		case "/api/user/", "/api/token/", "/api/redemption/":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"items": []any{}}})
		case "/api/subscription/admin/plans":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	capabilities := (NewAPI{}).DiscoverCapabilities(context.Background(), testTarget(server), Credential{
		"access_token": "secret", "user_id": "1",
	}, "1.0.0")
	byID := capabilityTestMap(capabilities)
	for _, id := range []string{
		CapabilityNewAPIChannelRead, CapabilityNewAPIChannelStatus,
		CapabilityNewAPIChannelTest, CapabilityNewAPIChannelBalance, CapabilityNewAPIChannelRouting,
		CapabilityNewAPIUserRead, CapabilityNewAPITokenRead, CapabilityNewAPISubscriptionRead,
		CapabilityNewAPIRedemptionRead, CapabilityNewAPIUserQuotaWrite, CapabilityNewAPITokenStatusWrite,
		CapabilityNewAPITokenLimitsWrite, CapabilityNewAPIRedemptionStatusWrite, CapabilityNewAPIRedemptionValueWrite,
	} {
		if byID[id].State != domain.CapabilitySupported {
			t.Fatalf("capability %s = %+v", id, byID[id])
		}
	}
	if byID[CapabilityNewAPIChannelStatus].Evidence != "depends on "+CapabilityNewAPIChannelRead {
		t.Fatalf("write capability did not retain derived evidence: %+v", byID[CapabilityNewAPIChannelStatus])
	}
}

func TestSub2APITenantCapabilitiesUseOneReadOnlyProbeAndDerivedPerUserContracts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("capability discovery sent mutating method %s", r.Method)
		}
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case "/api/v1/admin/users":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	byID := capabilityTestMap((Sub2API{}).DiscoverCapabilities(context.Background(), testTarget(server), Credential{"api_key": "secret"}, "1.0.0"))
	for _, id := range []string{
		CapabilitySub2APIUserRead, CapabilitySub2APIUserKeysRead, CapabilitySub2APIUserRPMRead,
		CapabilitySub2APIPlatformQuotaRead, CapabilitySub2APIUserBalanceWrite, CapabilitySub2APIUserRPMWrite,
		CapabilitySub2APIKeyGroupWrite, CapabilitySub2APIKeyRateResetWrite, CapabilitySub2APIPlatformQuotaWrite,
	} {
		if byID[id].State != domain.CapabilitySupported {
			t.Fatalf("capability %s = %+v", id, byID[id])
		}
	}
	if byID[CapabilitySub2APIPlatformQuotaWrite].Evidence != "depends on "+CapabilitySub2APIPlatformQuotaRead {
		t.Fatalf("platform quota write was not safely derived: %+v", byID[CapabilitySub2APIPlatformQuotaWrite])
	}
}

func capabilityTestMap(values []domain.InstanceCapability) map[string]domain.InstanceCapability {
	result := make(map[string]domain.InstanceCapability, len(values))
	for _, value := range values {
		result[value.ID] = value
	}
	return result
}
