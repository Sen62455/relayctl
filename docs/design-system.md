# RelayCtl dashboard design system

This file records the implementation rules extracted from the approved desktop and mobile concepts.

## Visual direction

- Product type: dense operations console, not a marketing surface.
- Canvas: cool neutral `#f3f5f7`; panels are true white.
- Navigation: charcoal `#172027`, used only for the application rail.
- Platform accents: NewAPI cobalt, CPA/CPAMP cyan, Sub2API amber.
- Semantic accents: emerald healthy, amber degraded, coral down or incident.
- Geometry: 6-8 px radii, 1 px borders, almost no elevation.
- Icons: Lucide outline icons, 1.8-2 px stroke, 18-20 px in controls.

## Tokens

```text
canvas          #f3f5f7
surface         #ffffff
surface-muted   #f8fafb
ink             #182026
ink-muted       #68747d
border          #dce2e6
navigation      #172027
navigation-ink  #f4f7f8
edge            #2563eb
cpa             #0891b2
sub2api         #d97706
healthy         #059669
warning         #d97706
danger          #dc5a5a
radius-small    6px
radius-panel    8px
```

Spacing uses a 4 px base with common steps at 8, 12, 16, 20, 24, and 32 px.

## Typography

- UI stack: Inter when available, then PingFang SC, Microsoft YaHei, Segoe UI, sans-serif.
- Page title: 24 px / 32 px / 700.
- Section heading: 16 px / 24 px / 700.
- Metric value: 26 px / 32 px / 700.
- Body and controls: 14 px / 20 px / 500.
- Labels and captions: 12 px / 18 px / 500.
- Letter spacing is always `0`.

## Component inventory

- Desktop side rail and mobile bottom navigation.
- Slim top command bar with environment state and refresh command.
- Global health band with summary counts and last-sync time.
- Topology rail: NewAPI edge feeds separate upstream instance nodes.
- Six stable metric tiles with semantic icon colors.
- Edge/upstream line chart with separate series and no combined total.
- Instance table on desktop and list rows on mobile.
- Alert workspace with event queue, severity/status filters, rule editing, encrypted notification channels, delivery history, and incident timeline.
- Topology workspace with range controls, attribution coverage, route chains, fault localization, capacity pools, relationship CRUD, and unlinked-channel actions.
- Add-instance modal with platform-specific credential fields.
- Status dots and compact status labels; no decorative pills.

## Visible copy

Primary navigation is limited to: `统一总览`, `实例`, `资源`, `用量与成本`, `拓扑归因`, `事件`, `设置`.

The first viewport contains: `AI Gateway Control Plane`, global health state, `立即刷新`, `NewAPI 边缘`, `上游代理`, `边缘请求`, `上游尝试`, `成功率`, `P95 延迟`, `Token`, `预估成本`, and the notice `边缘请求与上游尝试分开统计`.

## Responsive rules

- At 900 px and below, hide the side rail and show the six primary work areas in a fixed bottom navigation; settings remains in the top bar.
- At 720 px and below, general metric tiles become a two-column grid; topology summary items and route-chain endpoints stack vertically where needed.
- The instance table becomes a compact list; action buttons remain at least 40 px tall.
- Charts keep a stable 260 px height and shorten axis labels instead of shrinking type with viewport width.
- Topology relationship controls wrap below the endpoint copy on narrow screens, and every route, dialog, and fixed navigation state must preserve zero horizontal document overflow.
