package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const replaceableUsageSnapshotStream = "usage_dimensions"

var replaceableUsageSnapshotStreams = map[string]struct{}{
	domain.CollectionStreamUsage:   {},
	replaceableUsageSnapshotStream: {},
}

type usageSnapshotPlan struct {
	sourceStream string
	from         time.Time
	to           time.Time
	sourceKeys   []string
	sourceKeySet map[string]struct{}
}

func prepareUsageSnapshotPlans(collection domain.UsageCollection) ([]usageSnapshotPlan, error) {
	if len(collection.SnapshotRanges) == 0 {
		return nil, nil
	}

	plans := make([]usageSnapshotPlan, 0, len(collection.SnapshotRanges))
	plannedStreams := make(map[string]struct{}, len(collection.SnapshotRanges))
	for _, snapshot := range collection.SnapshotRanges {
		stream := strings.TrimSpace(snapshot.SourceStream)
		if _, allowed := replaceableUsageSnapshotStreams[stream]; !allowed {
			return nil, fmt.Errorf("%w: usage snapshot stream", ErrConflict)
		}
		if snapshot.From.IsZero() || snapshot.To.IsZero() || !snapshot.From.Before(snapshot.To) {
			return nil, fmt.Errorf("%w: usage snapshot range", ErrConflict)
		}

		from := snapshot.From.UTC()
		to := snapshot.To.UTC()
		for _, existing := range plans {
			if existing.sourceStream == stream && from.Before(existing.to) && existing.from.Before(to) {
				return nil, fmt.Errorf("%w: overlapping usage snapshot ranges", ErrConflict)
			}
		}
		plans = append(plans, usageSnapshotPlan{
			sourceStream: stream,
			from:         from,
			to:           to,
			sourceKeySet: map[string]struct{}{},
		})
		plannedStreams[stream] = struct{}{}
	}

	for _, bucket := range collection.Buckets {
		if _, planned := plannedStreams[bucket.SourceStream]; !planned {
			continue
		}
		if strings.TrimSpace(bucket.SourceKey) == "" || !bucket.BucketStart.Before(bucket.BucketEnd) || (bucket.MeasurementLayer != domain.MeasurementEdge && bucket.MeasurementLayer != domain.MeasurementUpstream) {
			return nil, fmt.Errorf("%w: usage snapshot bucket", ErrConflict)
		}
		matched := false
		for index := range plans {
			plan := &plans[index]
			if bucket.SourceStream != plan.sourceStream || bucket.BucketStart.Before(plan.from) || bucket.BucketEnd.After(plan.to) {
				continue
			}
			plan.sourceKeySet[bucket.SourceKey] = struct{}{}
			matched = true
			break
		}
		if !matched {
			return nil, fmt.Errorf("%w: usage snapshot bucket outside declared range", ErrConflict)
		}
	}

	for index := range plans {
		plan := &plans[index]
		plan.sourceKeys = make([]string, 0, len(plan.sourceKeySet))
		for key := range plan.sourceKeySet {
			plan.sourceKeys = append(plan.sourceKeys, key)
		}
		sort.Strings(plan.sourceKeys)
	}
	sort.Slice(plans, func(i, j int) bool {
		if plans[i].sourceStream != plans[j].sourceStream {
			return plans[i].sourceStream < plans[j].sourceStream
		}
		return plans[i].from.Before(plans[j].from)
	})
	return plans, nil
}
