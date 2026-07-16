package domain

import (
	"slices"
	"testing"
)

func TestCollectionStreamsForDataPlatforms(t *testing.T) {
	want := []string{CollectionStreamHealth, CollectionStreamResources, CollectionStreamUsage, CollectionStreamRequests}
	for _, kind := range []PlatformKind{PlatformCLIProxyAPI, PlatformSub2API, PlatformNewAPI} {
		if got := CollectionStreamsFor(kind); !slices.Equal(got, want) {
			t.Fatalf("CollectionStreamsFor(%q) = %v, want %v", kind, got, want)
		}
	}
	cpampWant := []string{CollectionStreamHealth, CollectionStreamResources, CollectionStreamUsage}
	if got := CollectionStreamsFor(PlatformCPAMP); !slices.Equal(got, cpampWant) {
		t.Fatalf("CollectionStreamsFor(%q) = %v, want %v", PlatformCPAMP, got, cpampWant)
	}
}
