# Design concept

The initial dashboard and mobile concepts were generated with the built-in Image Gen tool before implementation. The generated previews remained inline in the Codex task; this document preserves the production brief used to create and review them.

## Desktop concept prompt

```text
Use case: ui-mockup
Asset type: complete desktop dashboard concept for an open-source AI gateway control plane
Primary request: Design a polished Chinese operations dashboard that unifies monitoring of CLIProxyAPI/CPAMP, Sub2API, and NewAPI. Use the supplied screenshots only for domain and information-density reference; create an original design.
Composition: compact charcoal left navigation, slim command bar, global health summary, NewAPI edge-to-upstream topology, separate edge/upstream KPI tiles, dual-series trend chart, instance health table, and recent incidents.
Palette: cool gray canvas, white panels, charcoal navigation, emerald health, cobalt NewAPI, cyan CPA/CPAMP, amber Sub2API, coral incidents. No gradients.
Constraints: dense operational tool, 8 px maximum panel radius, accessible contrast, no nested cards, no oversized headings, no decorative blobs, no glassmorphism, no stock imagery.
```

## Mobile concept prompt

```text
Use case: ui-mockup
Asset type: responsive mobile counterpart of the same control plane
Composition: compact top bar, global state, vertical edge-to-upstream topology, two-column KPI grid, instance health list, condensed trend, and primary-work-area bottom navigation.
Required notice: 边缘请求与上游尝试分开统计
Constraints: same palette and component family as desktop, thumb-friendly controls, no clipped labels or overlapping controls.
```

## Accepted comparison points

1. A quiet light canvas with charcoal navigation rather than an all-dark dashboard.
2. NewAPI is visually separated as the edge source; CPA/CPAMP/Sub2API form the upstream group.
3. Edge requests and upstream attempts appear as separate metrics and chart series.
4. Desktop uses a dense table; mobile uses compact instance rows and bottom navigation.
5. Panels use restrained borders and 6-8 px radii without gradients or nested card stacks.
