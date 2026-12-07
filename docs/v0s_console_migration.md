# Console migration to v0s

## Status

This document describes the current migration contract and remaining work.
Only fields described as implemented are available; proposed additions must not
be used to advertise readiness. An updated protobuf client alone does not
establish that the running backend implements the requested behavior.

Nais API serves vulnerability reads and assessments from v0s. The v13s client
and its GraphQL operations have been removed. Historical v13s activity remains
readable from the API database.

The vulnerability models and activity log handlers, including historical v13s
entries, live in `internal/v0s`. Their GraphQL contract is collected in
`internal/graph/schema/v0s.graphqls`; historical event types and payloads remain
unchanged.

### Removed v13s GraphQL contract

The legacy fields below are removed, not redirected. Verify the deployed
operations of Console, TPT (previously using `image.vulnerabilities`), and
other known clients against the new schema before merging the removal.

| Removed surface                                           | Migration                                                                                                                                       |
| --------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `cve` / `cves`                                            | `vulnerability(identifier:)` for advisory details; `vulnerabilityFindings.vulnerabilities` for filtered groups                                  |
| Tenant/team `vulnerabilitySummary`                        | The corresponding `vulnerabilityFindings.summary`                                                                                               |
| Tenant `vulnerabilitySummaries`                           | `vulnerabilityFindings.affectedWorkloads` with `vulnerabilityOverview` for affected workloads; `Team.workloads` for complete inventory          |
| Team `vulnerabilitySummaries`                             | `Team.workloads` with each workload's `vulnerabilityOverview`                                                                                   |
| `ContainerImage.vulnerabilities` / `vulnerabilitySummary` | `Workload.vulnerabilityFindings` / `vulnerabilityOverview`                                                                                      |
| `CVE.workloads`                                           | Filter `vulnerabilityFindings` by `vulnerabilityIdentifiers`; select `affectedWorkloads` for distinct workloads or `nodes` for package findings |
| Image `sbom` / `hasSBOM`, legacy workload SBOM filter     | `Workload.vulnerabilityCoverage` and `TeamWorkloadsFilter.vulnerabilityCoverageStatuses`                                                        |
| `ContainerImage.workloadReferences`                       | Current inventory through `Team.workloads` and workload image references                                                                        |
| `updateImageVulnerability`                                | `setVulnerabilitySuppressions` / `deleteVulnerabilitySuppressions` after assessment migration                                                   |
| Legacy workload severity ordering                         | The corresponding `VULNERABILITY_UNIQUE_*` ordering on `Team.workloads`; counts are not equivalent                                              |

Summary and ordering replacements are not drop-in equivalents: v0s distinguishes
findings, unique vulnerabilities and workloads, and its scan coverage is not the
legacy SBOM pipeline status. Review the counting and coverage semantics below.
History, mean-time-to-fix, risk scores, operational-priority filtering and
risk/priority ordering are being retired without replacement. Legacy team
ordering, workload SBOM ordering, scan-time ordering and processing-start
timestamps also have no replacement ordering or timestamp where stated in the
schema.

Removed finding and summary Node types can no longer be fetched with `node`.
Historical `VULNERABILITY_UPDATED` entries retain their payload, filter and Node
IDs. They are available via `ContainerImage.activityLog` or tenant `activityLog`
without a team filter. They were recorded without a team or environment and are
not returned by team logs. v0s assessment events remain separate.

Assessment writes no longer require a separate API flag. Removing v13s does not
import assessments. Direct v0s writes do not replicate back to v13s for rollback.

Of the vulnerability-derived Issues, only `MISSING_SBOM` remains produced.
`VULNERABLE_IMAGE` and `EXTERNAL_INGRESS_URGENT_VULNERABILITY` are retired;
Issue connections, facets and workload severity scores exclude these rows
before the first checker snapshot removes them from storage.
Their GraphQL types and fields, including `VulnerableImageIssue.riskScore`,
remain unchanged for compatibility. No v0s risk score is fabricated.
`MISSING_SBOM` uses v0s directly from deployment, without a source-selection
flag or fallback to v13s. Outside fake mode, `MISSING_SBOM` checks are skipped
when `V0S_ENDPOINT` is unset.

For local development, `WITH_FAKE_KUBERNETES=true` with no `V0S_ENDPOINT`
uses an in-process fake v0s client populated from the local application/job
inventory. It provides synthetic findings, summaries, coverage and in-memory
assessments without a running v0s service. An explicit endpoint always takes
precedence. Workloads named `no-errors` or `priority-none` have no findings;
names containing `no-sbom` have missing SBOM coverage. Fake assessments are
lost on restart.
Non-fake deployments can start without `V0S_ENDPOINT`; v0s operations then
return configuration errors.

Live-selection pagination is automatic for real v0s endpoints. The local fake
retains strict selection binding because it uses positional cursors, not
exclusive keyset boundaries.

## Implementation gaps

| Capability                       | Current implementation                                                                                                    | Required work                                           |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| Findings and advisory details    | Existing v0s resolvers, including workload scopes, EPSS, KEV, fixed version and assessments                               | Extend these fields, not another finding API            |
| Finding pagination               | Bidirectional keyset pagination, server-side severity/identifier ordering; filter/order/workload-bound cursors            | Deploy v0s v0.12.0 support before this API version      |
| Finding counts/facets            | Full-selection facets and summaries; shared team/environment/label selection, distinct vulnerability/workload totals      | Verify deployed backend conformance                     |
| Coverage                         | Complete API inventory in workload facets and tenant/team summaries                                                       | Verify deployed inventory reconciliation                |
| Workload selection               | Global `TeamScopeInput` and environment/label filters; existing team/environment/workload scopes                          | No additional API selection contract needed             |
| Workload/vulnerability overviews | Unique-vulnerability groups, affected-workload connection, batch-loaded workload counts and team unique-severity ordering | No additional backend release needed for CVE navigation |
| Assessment writes                | Team-authorized, gated v0s batches with best-effort activity logging                                                      | Verify set and delete before enablement                 |
| Vulnerability Issues             | KEV producers retired; MISSING_SBOM uses only v0s                                                                         | Verify deployed coverage before deployment              |
| Manual reanalysis                | No public v0s RPC                                                                                                         | Do not expose a working reanalysis control              |

### GitHub contract status

- The client and service now live together in
  [nais/v0s](https://github.com/nais/v0s), with the lightweight client module at
  `github.com/nais/v0s/api`. Nais API pins `v0.15.0`; the old external
  `github.com/nais/v0s-api` module is no longer used.
- The published contract includes finding ordering, package-type filters/facets,
  paginated unique-vulnerability and workload overviews, shared workload selection,
  and vulnerability/coverage summaries. See
  [nais/v0s#10](https://github.com/nais/v0s/pull/10),
  [nais/v0s#11](https://github.com/nais/v0s/pull/11),
  [nais/v0s#12](https://github.com/nais/v0s/pull/12),
  [nais/v0s#13](https://github.com/nais/v0s/pull/13), and
  [nais/v0s#14](https://github.com/nais/v0s/pull/14).
  Finding ordering and package-type filters/facets are integrated in GraphQL.
  Unique-vulnerability groups and per-workload counts are integrated in GraphQL.
  Tenant/team summaries are integrated on the existing finding connection;
  the gap table describes remaining API adapter work, not missing backend reads.
- Identifier filtering always uses repeated `vulnerability_ids`, including for
  one ID. The old singular field is reserved. CVSS is absent from the v0s
  contract.
- Durable assessment-event delivery is not part of this pinned contract.
- [nais/v0s#21](https://github.com/nais/v0s/pull/21) adds independent traversal
  direction and both PageInfo existence flags for findings, vulnerability
  groups and suppressions. API uses this contract for `last`/`before` without
  changing the selected presentation order.

Workload enrichment uses the simplified overview contract from
[nais/v0s#16](https://github.com/nais/v0s/pull/16): finding filters and batch
selection, without affected-only selection, custom workload ordering or per-row
cursors. API follows `next_page_token` until the batch is complete and accepts
responses with or without `ListWorkloadsResponse.total_count`, including empty
pages. This field is not an overview-support marker and is not used for UI
pagination. Matching current-image workloads must still include `finding_counts`
and `severity_counts`; missing counts, nil responses, backend failures and
non-advancing continuation tokens remain errors. Other totals are unchanged.

Deploy this API compatibility change to **all affected tenants before v0s stops
sending workload `total_count`**. Both response formats work during the
transition. After v0s stops sending the field, rollback to an older nais/api that
requires it also requires a compatible v0s version that still sends it. Restore
that v0s compatibility before rolling API back; do not run the older API against
responses that omit the field.

Published contracts and source inspection do not verify deployed tenant
versions. Deploy compatible backend support before enabling new API features;
API fakes alone cannot establish backend conformance.

### CVE navigation: workload identity

The existing filtered workload aggregates can identify affected workloads without
enumerating findings: API can load aggregates for its metadata-selected inventory,
keep workloads with matching findings, and sort before pagination. This costs
O(selected workloads), not O(findings), and package duplicates do not add rows.

The pinned protobuf `WorkloadRef` and `WorkloadSelector` identify workloads only by
environment/team/name, matching the backend workload primary key. This is
consistent with the platform invariant: naiserator rejects resource generation
for an application if a job with the same name exists in the same team/environment,
and vice versa. Both directions have regression fixtures:

- [Application name check](https://github.com/nais/naiserator/blob/master/pkg/generators/application.go#L76)
- [Job name check](https://github.com/nais/naiserator/blob/master/pkg/generators/naisjob.go#L61)
- [Application conflict fixture](https://github.com/nais/naiserator/blob/master/pkg/resourcecreator/testdata/error_name_conflict.yaml)
- [Job conflict fixture](https://github.com/nais/naiserator/blob/master/pkg/resourcecreator/testdata/naisjob/error_name_conflict.yaml)

Workload type is therefore not a backend prerequisite for CVE navigation or
assessment keys. API should retain current-image reconciliation and existing
workload node identities. Defensive app/job collision tests do not establish a
supported deployment scenario and must not drive a backend identity migration.
No suppression flag or default needs to change for this reason.

## Selection and counting semantics

### Context-specific filter inputs

Each field takes a single `filter`, combining all criteria supported in that
context. Query variables must use the corresponding input type:

| Field                                       | Filter input                                     |
| ------------------------------------------- | ------------------------------------------------ |
| `Query.vulnerabilityFindings`               | `VulnerabilityFindingsFilter`                    |
| `Team.vulnerabilityFindings`                | `TeamVulnerabilityFindingsFilter`                |
| `TeamEnvironment.vulnerabilityFindings`     | `TeamEnvironmentVulnerabilityFindingsFilter`     |
| `Workload.vulnerabilityFindings`            | `WorkloadVulnerabilityFindingsFilter`            |
| `Workload.vulnerabilityOverview`            | `WorkloadVulnerabilityOverviewFilter`            |
| `Query.vulnerabilitySuppressions`           | `VulnerabilitySuppressionFilter`                 |
| `Team.vulnerabilitySuppressions`            | `TeamVulnerabilitySuppressionsFilter`            |
| `TeamEnvironment.vulnerabilitySuppressions` | `TeamEnvironmentVulnerabilitySuppressionsFilter` |

`Application` and `Job` implement the Workload fields with the interface's exact
argument types, as GraphQL requires. Shared nested finding criteria in
`TeamWorkloadsFilter.vulnerabilityFilter` still use `VulnerabilityFindingFilter`;
that is not a top-level field filter.

This replaces the previous shared top-level finding/suppression types and the
separate `workloadFilter` argument. Move environments/labels (and global
`teamScope`) into the field's single filter alongside finding criteria, and
update typed variables.
Finding, assessment and coverage semantics are unchanged.

### Workload selection

Current finding and summary scopes select team, environment and workload.
`Team.vulnerabilityFindings(filter:)` and `Team.workloads(filter:)`
share the authoritative API workload inventory and existing environment/label
matching. All labels are ANDed: an omitted value requires the key to exist;
an explicit empty string requires an empty value. Environment values are ORed.
Selection applies to finding rows, facets, summaries and nested vulnerability
groups before pagination. The team finding filter exposes only environments
and labels as workload criteria; the unique-count sorting path additionally accepts
`vulnerabilityCoverageStatuses` from `TeamWorkloadsFilter`. Other workload
predicates are not supported with unique-count sorting. The legacy SBOM filter
has been removed for all sort orders.
Global `vulnerabilityFindings(filter:)` accepts the same environment/label
selection and the existing `TeamScopeInput`. `{memberOfViewer: true}` selects
the viewer's teams; explicit `teamSlugs` and membership-derived teams are a
union, intersected with environments and labels. It does not impose a new
membership requirement on ordinary reads. Without a team restriction, the full
API inventory remains selected. An explicit empty `teamSlugs: []`, or a viewer
with no memberships using `memberOfViewer: true`, selects no workloads, even
for an administrator. A restricted empty selection never becomes unrestricted.
These rules apply equally to findings, groups, facets, summary and
`affectedWorkloads`. Existing read authorization is unchanged.

Finding predicates select vulnerability IDs/aliases, package/PURL, package type,
severity, available fix, KEV and assessment presence. `suppressed` defaults to
`EXCLUDE`; `INCLUDE` and `ONLY` retain their existing meaning. For the existing
positive-only fix/KEV predicates, false or omission means no restriction, not
"only without".

All counts and facets describe the full filtered selection, not the fetched
page, including when a page is empty:

- **Finding count:** one vulnerability/package finding in one workload's current
  image. Several PURLs can contribute several findings for one vulnerability.
  Findings in a shared image count separately for each affected workload.
- **Unique vulnerability count:** distinct canonical vulnerability identifiers.
  Aliases do not add another vulnerability.
- **Affected workload count:** distinct current workloads with matching findings.
- **Severity counts:** finding facets count findings. Summary and workload
  `vulnerabilityOverview.countsBySeverity` count unique canonical vulnerabilities,
  each once at its highest recognized severity among matching findings (UNKNOWN
  if all are UNKNOWN). The summary deduplicates across the whole selection;
  workload rows deduplicate within that workload. These counts need not add up
  across rows.
- **KEV counts:** explicitly distinguish findings, unique vulnerabilities and
  unique workloads. A `CountFindings` vulnerability bucket is a finding count,
  not a distinct workload count.
- **Coverage:** counts all workloads matching workload predicates, including
  clean and pending workloads. Finding predicates and affected-only filtering
  do not shrink this denominator. Missing/stale scans do not mean clean.

Workload lists remain authoritative in API and retain their existing filters
and pagination. Each workload exposes `vulnerabilityOverview(filter:)`; the
finding filter changes its counts, not membership in the workload list.
The request-scoped loader fetches server-aggregated counts in batches for the
requested workload identities, grouped by effective finding filter.
API workload identities and overview caches distinguish application from job,
even when name, team and environment are identical. Each item is reconciled
against its own deployed image; a backend record for the other item's image
cannot provide its counts or scan status. Backend selectors remain deduplicated
by environment/team/name, while summary coverage counts each selected API identity.
Workloads not yet observed by v0s, or whose deployed image reference has changed,
remain in the list as PENDING with zero known findings. Those zeroes do not mean
clean. Backend errors and unsupported overview responses are errors, not pending
fallbacks. A matching workload's coverage is independent of its finding filter.
`Team.workloads` supports `VULNERABILITY_UNIQUE_CRITICAL`, `HIGH`, `MEDIUM`,
`LOW` and `UNKNOWN` order fields (all with the `VULNERABILITY_UNIQUE_` prefix).
These sort on the corresponding unique-severity bucket, using the same
`filter.vulnerabilityFilter` supplied to each row's `vulnerabilityOverview(filter:)`.
This filter changes counts, not membership or coverage. Passing it with a
non-vulnerability or omitted order field is an error. Legacy
`VULNERABILITY_SEVERITY_*` workload ordering is no longer available.
`Team.vulnerabilityFindings` combines environments, labels and finding
predicates in a single `TeamVulnerabilityFindingsFilter`.
`vulnerabilityFindings.affectedWorkloads` is the affected-only list for both
global and team CVE navigation. Unlike the complete workload list, it includes
only workloads with at least one matching current-image finding.

Package types are PURL ecosystems. Facets follow the complete filter, including
any selected package type, consistently with the existing finding facets.

## Ordering and pagination

Finding, vulnerability-group, affected-workload and suppression connections use
`first`/`after` and `last`/`before`, defaulting to 20 with a range of 1..200.
As with existing API pagination, `last` requires `before`; `first` with `before`
and `last` with `after` are rejected. When both sizes are supplied, `last` wins.
Supplying both cursors is rejected. A `before` cursor without a size uses 20.

Omitting finding `orderBy` preserves environment, team, workload, identifier
and package URL ascending. Set `orderBy: {field: SEVERITY, direction: DESC}`
for CRITICAL, HIGH, MEDIUM, LOW, UNKNOWN. Ascending is UNKNOWN, LOW, MEDIUM, HIGH,
CRITICAL. UNKNOWN is first in ASC and last in DESC. Severity ties use canonical
identifier ascending, then environment/team/workload/PURL ascending. Identifier
ordering uses bytewise, case-sensitive collation with the same workload/PURL
identity tie-breakers. Both fields support ASC and DESC.

Sort the entire selection on the server before limiting it. In strict mode
(used by the local fake), cursors bind to operation, normalized filter, resolved workload/team
selection and effective ordering. Reject mismatches; changing filters or ordering
starts a new traversal.
The finding adapter passes an explicit current-workload selector to the backend,
so package facets exclude removed workloads and stale deployed images before
pagination. Empty selections remain explicitly empty, not unrestricted.
In strict mode, changes to the resolved workload selection also require a restart.
Deterministic ordering does not imply a snapshot across concurrent updates.
Do not fetch all findings in Console or API to emulate sorting or grouping.

For the pagination upgrade specifically, old severity-ASC finding/group cursors
and old suppression cursors require restart; other compatible cursors retain
their format. Cursor binding excludes page size and traversal direction, so the
same edge can be used with `after` or `before`. Backend seeks are exclusive and
return rows in the selected presentation order in both directions. API refills
bounded pages and probes outside edges with the same current-image/inventory
predicate; backend rows discarded by API do not create phantom next/previous
pages. This may traverse discarded rows but does not collect all findings to
simulate reverse pagination.

`hasNextPage` and `hasPreviousPage` describe retained rows outside the returned
page, not whether a request contained a cursor. Empty pages have null start/end
cursors and zero `pageStart`/`pageEnd`. Empty `after` pages report previous rows
on or before the boundary; empty `before` pages report next rows on or after it.
Deleted boundaries still support seeking. `pageStart`/`pageEnd` retain display
position bookkeeping from the cursor, not guaranteed absolute ranks across
live-data changes; neither controls a backend seek.

### Team security ordering cursors

Security ordering that uses batch summaries requires a v0s server with
`BatchGetTeamSummaries` support. The client contract was published in
[`api/v0.15.0`](https://github.com/nais/v0s/tree/api/v0.15.0) after
[nais/v0s#29](https://github.com/nais/v0s/pull/29) merged. Verify server support
before enabling `UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES` in Console.

For `teams` ordered by `UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES`, each request recomputes the full
authorized, filtered ranking before taking a page. An edge cursor can be used
with either `first`/`after` or `last`/`before`. It remains valid when summary
values change but the ranked team slugs stay in the same order. This does not
give Console a snapshot of the summary values across pages.

A change to the sort, filter or ranked team list invalidates the cursor. This
includes a change in the teams selected by `teamScope.memberOfViewer`. On
`Cursor does not belong to this team ordering or selection; restart without a cursor`,
discard the old cursors and any accumulated rows, then request the first page
with the same sort and filters and neither `after` nor `before`. Treat backend
failures as errors, not as cursor invalidation. Reset pagination when switching
sorts or filters: ordinary `SLUG` pagination retains its offset cursors and
rejects security-order cursors.

### Live selection rollout

[nais/v0s#23](https://github.com/nais/v0s/pull/23) is published in client
`api/v0.13.0`, commit `95d3c0cf41f1fa991223d5970b1d103e7e1cf734`.
[Release run](https://github.com/nais/v0s/actions/runs/46407773273) passed checks,
published the client and server/chart `2026-11-30-122302-95d3c0c`, and confirmed
deployment in `ci-nais`. Other management targets were submitted without waiting;
this does **not** confirm that all tenant replicas have completed rollout.

Real v0s clients always use live selection; there is no separate activation flag
or tenant opt-in. The local fake remains in strict mode. Live selection affects
only paginated findings and nested unique-vulnerability groups.
There is no GraphQL change and no change to suppressions or `affectedWorkloads`.

For real v0s clients, API derives a server-only `v1.` SHA-256/base64url selection key
from explicit team/environment/workload scope, normalized environment/label
predicates, and the effective resolved team scope. Authenticated reads remain
globally permitted; roles matter when resolving `memberOfViewer`. Keys preserve
the distinction between unrestricted and restricted-empty team scopes and do not
contain inventory members, workload images, image references or digests.

Each GraphQL request reauthorizes, resolves memberships and rebuilds the selected
API inventory and its current-image backend selector. Every list/refill/probe
uses that request's same explicit selector, even when empty. API's version-2
wrapper binds operation, logical key, normalized finding criteria (including
explicit scope), and presentation order, in a separate live binding domain.
Package criteria use the pinned backend's canonical PURL rules when binding:
versioned PURLs retain qualifiers/subpath; versionless PURLs match the package
key, excluding qualifiers/subpath. Only a cloned binding filter is normalized;
the backend request and strict-mode bindings remain unchanged.
The wrapper is checked before the corresponding backend list RPC. Only its
unchanged backend token controls exclusive seeking; its offset is display
bookkeeping. Page size and traversal direction are not bound.

Inventory or image churn with unchanged logical criteria no longer invalidates
the API wrapper. Changes to effective team scope, metadata, finding criteria or
order still require restart. Existing strict wrappers produce an explicit
restart error in live mode; live wrappers are rejected in strict mode. Totals,
facets and coverage still describe the current full filtered selection. The
backend uses its per-RPC snapshot, not a snapshot spanning GraphQL pages or
refill calls. Changed rows or sort values can be skipped or observed again.

Rollout order:

1. Verify the released client and confirm compatible v0s server versions on
   **every replica reachable through each tenant API endpoint**, including during
   rolling updates. Older servers may silently ignore the new protobuf field;
   successful RPCs are not a capability check.
2. After compatible server rollout is confirmed, deploy this API. Real endpoints
   immediately use live selection; no subsequent configuration rollout is needed.
3. Restart existing Console cursor chains without `after`/`before` and measure
   the traversal below.
4. To roll back to strict mode, revert to the previous API version and restart
   cursor chains. Do not rewrite backend tokens or reuse a chain across modes.

Measure the global Console flow after deployment using the query below with
`filter: {suppressed: INCLUDE}`, severity DESC, and page size 20. Record request
latency, error rate (especially cursor-binding errors), returned count and
PageInfo for first page, Next (`after: endCursor`) and Previous
(`last: 20, before: startCursor`, omitting `first` and `after`). Repeat across
normal inventory reconciliation/image changes, retaining the original cursor
and unchanged filters/order; use an approved test workload to force churn if
needed. Check that removed/out-of-selection workloads are not returned and an
explicit `teamScope: {teamSlugs: []}` yields no rows. Use a fresh chain for changed
filters/order. Compare latency and binding-error rate with the strict baseline;
do not require stable totals, absolute page ranks or exactly-once traversal.
Deploying this API activates live selection for real endpoints. No production
deployment is performed as part of preparing this change.

```graphql
query GlobalVulnerabilityPage($first: Int, $after: Cursor, $last: Int, $before: Cursor) {
	vulnerabilityFindings(filter: { suppressed: INCLUDE }) {
		vulnerabilities(
			first: $first
			after: $after
			last: $last
			before: $before
			orderBy: { field: SEVERITY, direction: DESC }
		) {
			nodes {
				vulnerabilityIdentifier
				severity
				affectedWorkloadCount
			}
			pageInfo {
				totalCount
				hasNextPage
				hasPreviousPage
				startCursor
				endCursor
				pageStart
				pageEnd
			}
		}
	}
}
```

### Findings-page dependencies

The same loading rules apply to `vulnerabilityFindings` on Query, Team,
TeamEnvironment, Application and Job. Selecting only `summary`, `vulnerabilities`,
`affectedWorkloads` or `__typename` does not fetch the parent findings page
(`ListFindings`). `summary` uses `GetSummary`, `vulnerabilities` uses
`ListVulnerabilities`, and `affectedWorkloads` uses workload overviews.
Parent pagination arguments are optional: `first: 1` is not necessary for
aggregate-only queries, and omitting it does not fetch a default findings page.

Global queries selecting only `summary` (and optionally `__typename`) project
workload name, namespace, labels, `spec.image` and `status.effectiveImage` from
the watcher cache before converting applications and jobs. They do not decode
the rest of each workload's specification. Effective images still take
precedence over spec images, user-label/environment/team filters are unchanged,
and terminating workloads remain included. The projection is request-local and
does not mutate or replace cached Kubernetes objects. Queries selecting other
connection fields retain full workload conversion.

This removes unnecessary object decoding, not the current-image reconciliation:
the selected workloads still go through `ListWorkloads` before `GetSummary`.
Missing or stale backend images still contribute PENDING coverage, unresolved
images remain in the summary selector, and parent cursor validation still runs.
Local selection benchmarks are not an end-to-end latency guarantee; compare the
existing phase histograms and client TTFB before and after deployment.

Selecting parent `nodes`, `edges`, `pageInfo` or `facets` retains findings-page
loading. In particular, package-type facets need `PackageTypeCounts` from
`ListFindings`; they are not replaced with empty facets. CLI team summaries
that request both `summary` and `facets` therefore still need findings.
Aliases, fragments and `@skip`/`@include` follow the effective field selection.

Console CVE details select `summary` and `affectedWorkloads`, then finding rows
inside each returned application or job. Those per-workload finding pages remain
necessary; only the redundant parent page is skipped. Nested `nodes` or
`pageInfo` do not force their ancestor connection to load a findings page.

Authorization, current workload/image selection and parent argument/cursor
validation still run even when the findings page is unused. The nested CVE
connection retains its own cursor, bidirectional pagination and exact filtered
total. This optimization requires only an API rollout, with no Console, GraphQL
or v0s server change and no additional cursor restart.

To measure without tracing, compare the same global/team overview and CVE detail
queries, variables and page traversal before and after deployment. Summary-only
or CVE-list-only requests should contribute zero `ListFindings` calls. CVE details
should lose the parent findings-page call but retain requested workload pages;
mixed queries selecting parent findings/facets still need findings calls.
Record client latency, existing GraphQL field timing
(`Query/vulnerabilityFindings` or the corresponding scoped field), and Grafana
deltas for RPC counts and cumulative duration of `ListFindings` and
`ListVulnerabilities` over a bounded measurement window.
Counters aggregate all traffic, so use a quiet window and record background
traffic; the deltas cannot attribute individual calls to GraphiQL.
Fewer RPCs alone do not prove lower end-to-end latency. Do not promise a fixed
reduction or treat this as an optimization of `ListVulnerabilities` or inventory
lookups.

Global `Query.vulnerabilityFindings` also records
`gql_v0s_phase_duration_seconds` histograms on the API's `/metrics` endpoint.
The labels are `phase` and `summary_only`; no workload identities or filters
are recorded. `summary_only="true"` means that the effective selection contains
`summary` and no other connection fields except `__typename`. Aliases, fragments
and directives are respected.

The phases are `workload_selection` (team lookup and watcher-backed workload
selection), `connection_setup` (the finding connection's full setup),
`reconciliation` (the workload/image reconciliation inside that setup), and
`summary` (the full summary load, including the gRPC call, validation and local
coverage conversion). `reconciliation` is included in `connection_setup`, so do
not add those durations together. For summary-only queries, the difference
between them measures the rest of connection setup, including selection/cursor
preparation. Failed phases are recorded too; a setup failure may mean that later
phases do not run. Mixed queries use `summary_only="false"` and may also record
phases from nested finding connections.

To isolate a query without tracing, scrape the same API pod before and after a
GraphiQL request through the normal proxy. Inspect
`gql_v0s_phase_duration_seconds_sum` and
`gql_v0s_phase_duration_seconds_count`, filtering on `summary_only="true"`.
For a successful isolated request each phase count should increase by one, and
the corresponding sum delta is its duration in seconds. If counters do not
increase, the request may have reached another replica. Background requests can
also contribute, and counter resets invalidate simple subtraction. These phases
do not include authentication before the resolver, proxy/ingress time, or the
entire HTTP response; they are not a replacement for end-to-end timing.

Console can use `endCursor` for Next and `startCursor` for Previous with the same
filter and order:

```graphql
query FindingPage($first: Int, $after: Cursor, $last: Int, $before: Cursor) {
	vulnerabilityFindings(
		first: $first
		after: $after
		last: $last
		before: $before
		orderBy: { field: SEVERITY, direction: DESC }
	) {
		nodes {
			vulnerabilityIdentifier
			severity
		}
		pageInfo {
			totalCount
			hasNextPage
			hasPreviousPage
			startCursor
			endCursor
			pageStart
			pageEnd
		}
	}
}
```

Initial variables: `{"first":20}`. Next: `{"first":20,"after":"<endCursor>"}`.
Previous: `{"last":20,"before":"<startCursor>"}`. The same argument mapping
applies to nested `vulnerabilities`, `affectedWorkloads`, and scoped
finding/suppression fields. Totals, summaries and facets cover the full filtered
selection in either direction.

Roll out the backend containing v0s v0.12.0 pagination support first, then this
API version, then Console's shared pagination flow. Missing backend PageInfo is
an explicit compatibility error, not a fallback to forward-only behavior.
Reset incompatible cursors on rollout. This does not activate assessment writes.

### Affected-workload pagination

`affectedWorkloads` inherits the parent workload selection and finding filter,
including vulnerability IDs/aliases and `suppressed`. Its own `first`/`after` or `last`/`before`
is independent of the parent finding page and order. The server filters and
deduplicates workloads before pagination; multiple matching packages produce
one row. `pageInfo.totalCount` is the full affected-workload total, not the
finding count. Rows are existing Workload nodes with stable `id` and `__typename`.

The fixed order is name, environment, team and workload type ascending, using
bytewise case-sensitive comparison. Cursors bind that order, effective scope,
resolved team selection, normalized metadata/finding filters and selected
workload identities/deployed images. Changing a filter, scope or deployed
selection requires a fresh traversal. Equivalent reordered/deduplicated
metadata filters are accepted. A deleted/nonmatching sort boundary can still
be resumed; this is not snapshot pagination.

API follows all backend workload-aggregate continuation pages for the selected
inventory, keeps positive filtered finding counts, then sorts and paginates.
Current-image reconciliation also uses an explicit selector for the selected
workloads, cached and batched per request. Empty selections do not fetch backend
workload inventory; restricted selections do not fetch tenant-wide inventory.
It does not enumerate finding pages to calculate membership. Cost is
O(selected workloads), not backend-sized affected-only pagination. Both directions
are sliced locally from the same deduplicated selection; no affected-only RPC is needed.
`facets.vulnerabilityCoverage` covers the entire metadata-selected inventory,
just like the parent summary, not just affected rows. Missing/stale scans
remain pending and are never inferred clean.

### Unique-severity workload ordering

Workloads without a completed scan (PENDING, NO_SBOM, FAILED and
UNRESOLVED_IMAGE) come **first in both ASC and DESC**, ordered by name,
environment and workload type ascending. Missing or obsolete backend inventory
remains PENDING. These workloads are not treated as measured zero-count clean
workloads. SCANNED workloads then sort by the selected unique-severity count,
with the same ascending identity tie-breakers in either direction. Scanned
zero-count workloads participate normally in the completed-scan group.
Default NAME ASC and all legacy ordering retain their behavior.

`TeamWorkloadsFilter.vulnerabilityCoverageStatuses` works with every unique-severity
order. It selects workloads matching any listed status from the full
environment/label-selected inventory before pagination, preserving the ordering
above. `pageInfo.totalCount` and `facets.vulnerabilityCoverage` describe this entire
status-filtered selection, not just the returned page. An omitted or empty status
list selects all statuses. Finding filters still change counts, not scan status.

Filtering and aggregation precede sorting and pagination. API bulk-loads v0s
aggregates for all selected team workloads, follows backend continuation and
shares the request cache with row overviews. It does not enumerate findings.
The cost is proportional to the selected team workload count; this is not
backend-sized count-sorted pagination.

The workload connection keeps its existing `first`/`after` and `last`/`before`
semantics. New unique-count modes issue versioned cursors bound to team,
normalized environments/labels and coverage statuses, finding filter, severity and direction.
Equivalent reordered/deduplicated filters and different page sizes are accepted;
key-only labels remain distinct from explicit empty values. Changed selections
or ordering, unsupported cursor versions and old unbound cursors are rejected.
Changing the status set invalidates cursors; changing only status order or duplicates
does not. Existing cursors without a status filter remain valid without one.
Legacy modes retain their offset cursors and reject new-mode cursors.
Positions are live offsets, not a snapshot: changed counts or inventory between
requests can shift page boundaries. Restart a traversal after such changes.

Unique-severity workload ordering requires no additional backend changes:
the pinned client already supports explicit selectors, filtered workload aggregates and summary
coverage independent of finding filters.

## Additive GraphQL navigation

Implemented without replacing legacy root queries:

- `vulnerabilityFindings.vulnerabilities`: paginated canonical vulnerability groups.
- `vulnerabilityFindings.affectedWorkloads`: paginated current API workloads
  with matching findings, globally and in existing scoped finding connections.
- `vulnerabilityFindings.summary`: full-selection finding, unique-vulnerability
  and workload counts, KEV counts and coverage. Available globally and through
  team/environment scopes without separate summary APIs.
- `Workload.vulnerabilityOverview`: server-aggregated counts and current-image
  coverage on existing workload lists, applications and jobs.

The vulnerability connection inherits the full parent scope and finding filter,
independently of the parent finding page and ordering. Its default order is
severity DESC, UNKNOWN last, then identifier ASC; it also supports identifier
and affected-workload-count ASC/DESC. Cursors bind that effective order, filter
and workload selection. Omitted order and explicit severity DESC are equivalent.
The full unique-vulnerability total comes from v0s, even on empty pages.
Overview rows are derived scoped statistics, not separate nodes; existing
advisory and workload nodes retain their identities.

Summary severity buckets count each canonical vulnerability once, at its highest
known matching severity across the full selection. These totals are computed
directly in v0s, never by summing per-workload unique counts or finding pages.
Finding filters do not narrow summary coverage: API inventory supplies the
denominator, matching v0s inventory supplies scan categories, and missing or
stale-image workloads add PENDING. Unresolved images remain a separate category.
The categories sum to the API workload total. Backend errors and missing summary
data fail explicitly. A changed backend workload total during reconciliation is
an error requiring retry; the two services do not share an inventory snapshot.

Advisory details still use `vulnerability(identifier:)`. Use that same canonical
ID or alias in the existing finding filter to navigate to affected workloads;
there is no parallel advisory or finding API. Complete workload lists still
come from API rather than the asynchronously updated v0s inventory.

```graphql
query Overviews(
	$team: Slug!
	$environments: [String!]
	$labels: [LabelFilter!]
	$packageType: String
	$onlyWithFix: Boolean
	$after: Cursor
	$workloadAfter: Cursor
) {
	team(slug: $team) {
		vulnerabilityFindings(
			filter: {
				environments: $environments
				labels: $labels
				packageType: $packageType
				onlyWithFix: $onlyWithFix
			}
		) {
			summary {
				findingCount
				uniqueVulnerabilityCount
				affectedWorkloadCount
				knownExploitedVulnerabilityCount
				knownExploitedWorkloadCount
				countsBySeverity {
					critical
					high
					medium
					low
					unknown
				}
				coverage {
					totalWorkloads
					scanned
					pending
					noSbom
					failed
					unresolvedImage
				}
			}
			vulnerabilities(
				first: 20
				after: $after
				orderBy: { field: AFFECTED_WORKLOAD_COUNT, direction: DESC }
			) {
				nodes {
					vulnerabilityIdentifier
					severity
					findingCount
					affectedWorkloadCount
					vulnerability {
						title
						knownExploited
						epss {
							score
							date
						}
					}
				}
				pageInfo {
					totalCount
					endCursor
					hasNextPage
				}
			}
		}
		workloads(
			first: 20
			after: $workloadAfter
			filter: {
				environments: $environments
				labels: $labels
				vulnerabilityFilter: { packageType: $packageType, onlyWithFix: $onlyWithFix }
			}
			orderBy: { field: VULNERABILITY_UNIQUE_CRITICAL, direction: DESC }
		) {
			nodes {
				name
				vulnerabilityOverview(filter: { packageType: $packageType, onlyWithFix: $onlyWithFix }) {
					findingCount
					uniqueVulnerabilityCount
					knownExploitedVulnerabilityCount
					countsBySeverity {
						critical
						high
						medium
						low
						unknown
					}
					coverage {
						status
						scannedAt
						error
					}
				}
			}
			pageInfo {
				totalCount
				endCursor
				hasNextPage
			}
		}
	}
}
```

Example variables for the same workload and finding selection in the summary,
sort and row counts:

```json
{
	"team": "my-team",
	"environments": ["prod"],
	"labels": [{ "key": "group", "value": "core" }],
	"packageType": "npm",
	"onlyWithFix": true
}
```

Coverage includes every matching workload, even with no matching findings or
no completed scan. The finding and workload page sizes do not change summary
counts or coverage.

Existing advisory and package-finding queries remain available:

```graphql
query Advisory {
	vulnerability(identifier: "CVE-2024-12345") {
		identifier
		title
		description
		references
		knownExploited
		epss {
			score
			date
		}
	}
}
```

```graphql
query Packages($after: Cursor) {
	team(slug: "my-team") {
		environment(name: "dev") {
			workload(name: "my-app") {
				vulnerabilityCoverage {
					status
					scannedAt
					error
				}
				vulnerabilityFindings(
					first: 25
					after: $after
					filter: { vulnerabilityIdentifiers: ["CVE-2024-12345"], suppressed: INCLUDE }
				) {
					nodes {
						vulnerabilityIdentifier
						purl
						packageKey
						installedVersion
						fixedVersion
						severity
						severitySource
						knownExploited
						suppression {
							state
							reason
							updatedBy
							updatedAt
						}
					}
					pageInfo {
						totalCount
						endCursor
						hasNextPage
					}
				}
			}
		}
	}
}
```

## CVE navigation examples

### Global CVE list

Use the existing finding connection as a shared selection container. Console
does not need to request finding rows to render this list:

```graphql
query GlobalCves($filter: VulnerabilityFindingsFilter, $after: Cursor) {
	vulnerabilityFindings(filter: $filter) {
		summary {
			findingCount
			uniqueVulnerabilityCount
			affectedWorkloadCount
			knownExploitedVulnerabilityCount
			coverage {
				totalWorkloads
				scanned
				pending
				noSbom
				failed
				unresolvedImage
			}
		}
		facets {
			packageTypes {
				value
				count
			}
		}
		vulnerabilities(first: 20, after: $after) {
			nodes {
				vulnerabilityIdentifier
				severity
				findingCount
				affectedWorkloadCount
				vulnerability {
					identifier
					knownExploited
					epss {
						score
						date
					}
				}
			}
			pageInfo {
				totalCount
				endCursor
				hasNextPage
			}
		}
	}
}
```

```json
{
	"filter": {
		"teamScope": { "memberOfViewer": true },
		"environments": ["dev"],
		"labels": [{ "key": "group", "value": "core" }],
		"packageType": "npm",
		"suppressed": "INCLUDE"
	}
}
```

### Global and team CVE details

The same details fragment works on global and team finding connections.
`$filter` must contain the selected CVE's canonical ID or alias. Supply the same
finding criteria in `$rowFilter`, whose type is specific to workload findings:
child workload connections do not implicitly inherit a parent's arguments.
Paginate their package findings separately if the selected rows contain more
than one finding page.

```graphql
fragment CveWorkloads on VulnerabilityFindingConnection {
	summary {
		findingCount
		uniqueVulnerabilityCount
		affectedWorkloadCount
		coverage {
			totalWorkloads
			scanned
			pending
			noSbom
			failed
			unresolvedImage
		}
	}
	affectedWorkloads(first: 20, after: $after) {
		nodes {
			id
			__typename
			name
			teamEnvironment {
				team {
					slug
				}
				environment {
					name
				}
			}
			vulnerabilityFindings(first: 100, filter: $rowFilter) {
				nodes {
					vulnerabilityIdentifier
					image {
						name
					}
					packageKey
					purl
					fixedVersion
					suppression {
						id
						state
						reason
						updatedBy
						updatedAt
					}
				}
				pageInfo {
					totalCount
					endCursor
					hasNextPage
				}
			}
		}
		pageInfo {
			totalCount
			endCursor
			hasNextPage
		}
		facets {
			vulnerabilityCoverage {
				totalWorkloads
				scanned
				pending
				noSbom
				failed
				unresolvedImage
			}
		}
	}
}

query GlobalCveDetails(
	$identifier: String!
	$filter: VulnerabilityFindingsFilter!
	$rowFilter: WorkloadVulnerabilityFindingsFilter!
	$after: Cursor
) {
	vulnerability(identifier: $identifier) {
		identifier
		title
		description
		references
		knownExploited
		epss {
			score
			date
		}
	}
	vulnerabilityFindings(filter: $filter) {
		...CveWorkloads
	}
}

query TeamCveDetails(
	$team: Slug!
	$identifier: String!
	$filter: TeamVulnerabilityFindingsFilter!
	$rowFilter: WorkloadVulnerabilityFindingsFilter!
	$after: Cursor
) {
	vulnerability(identifier: $identifier) {
		identifier
		title
		description
		references
		knownExploited
		epss {
			score
			date
		}
	}
	team(slug: $team) {
		vulnerabilityFindings(filter: $filter) {
			...CveWorkloads
		}
	}
}
```

For global details, retain the global list's workload criteria inside `$filter`
and add the selected identifier. For example:

```json
{
	"identifier": "CVE-2024-12345",
	"filter": {
		"teamScope": { "memberOfViewer": true },
		"environments": ["dev"],
		"labels": [{ "key": "group", "value": "core" }],
		"vulnerabilityIdentifiers": ["CVE-2024-12345"],
		"suppressed": "INCLUDE"
	},
	"rowFilter": {
		"vulnerabilityIdentifiers": ["CVE-2024-12345"],
		"suppressed": "INCLUDE"
	}
}
```

For team details, add `"team": "my-team"` and omit `teamScope` from `$filter`;
the team's identity is implicit. An alias is also accepted; returned finding identifiers
are canonical. `INCLUDE` lets the UI show assessed and unassessed packages;
`ONLY`/`EXCLUDE` select assessed/unassessed findings consistently in affected
rows, groups, facets and counts. They never narrow coverage.

## Assessments

### Bulk assessments for selected rows

There is no single assessment per CVE/workload row: each matching package and
repository has its own assessment. Read `suppression` on the selected rows'
findings, including subsequent package pages where needed. Build keys from
the workload's team/environment/name and each finding's `image.name`,
`packageKey` and canonical `vulnerabilityIdentifier`. Do not send a workload
node ID or image tag/digest as an assessment key. Deduplicate identical keys
and group selected rows into separate owning-team batches.

Use only the existing mutations, when writes are enabled:

```graphql
mutation AssessSelectedPackages($input: SetVulnerabilitySuppressionsInput!) {
	setVulnerabilitySuppressions(input: $input) {
		suppressions {
			id
			imageName
			packageKey
			state
			reason
		}
	}
}

mutation DeleteSelectedAssessments($input: DeleteVulnerabilitySuppressionsInput!) {
	deleteVulnerabilitySuppressions(input: $input) {
		deleted {
			environmentName
			workloadName
			imageName
			packageKey
			vulnerabilityIdentifier
		}
	}
}
```

Example set input (delete uses the same keys in `input.keys`):

```json
{
	"input": {
		"team": "my-team",
		"items": [
			{
				"key": {
					"environment": "dev",
					"workload": "my-app",
					"imageName": "registry.example/my-app",
					"packageKey": "pkg:npm/example",
					"vulnerabilityIdentifier": "CVE-2024-12345"
				},
				"state": "ACCEPTED_RISK",
				"reason": "Reviewed by the owning team"
			}
		]
	}
}
```

After a successful set/delete, refetch the v0s selection and discard affected
cursors if the selected filter changes. An `EXCLUDE` view may lose a row once
all its matching packages are assessed; `ONLY` may gain it. Existing team
authorization, atomic per-team batches and activity-log behavior remain
unchanged. There is no legacy write fallback.

### Existing assessment guarantees and rollout constraints

New assessments use only NOT_AFFECTED, FALSE_POSITIVE and ACCEPTED_RISK.
Their key is `(team, environment, workload, image repository, versionless
package key, canonical vulnerability ID)`. They survive image version changes,
but are not automatically shared across workloads or repositories.

Writes use `vulnerability:update` authorization for the whole owning-team
batch. The authenticated actor is supplied by API, not user input. v0s
canonicalizes keys and commits each set/delete batch atomically.

Activity logging is best effort. After the v0s batch commits, API attempts to
record an activity entry for each assessment returned by v0s, using the
authenticated actor and the returned assessment snapshot. API logs activity
write failures and continues processing the batch without failing the mutation.
Activity entries can be missing if a log write fails or API stops after the v0s
commit. Guaranteed delivery is not required for this rollout.

Importing old v13s assessments is a separate rollout responsibility. Do not
silently map RESOLVED or IN_TRIAGE to ACCEPTED_RISK. v0s's internal migration of
its own legacy assessment table is not a v13s import.

## Issues and reanalysis

`VULNERABLE_IMAGE` and `EXTERNAL_INGRESS_URGENT_VULNERABILITY` are no longer
produced for applications or jobs. Issue connections, facets and workload
severity scores exclude existing rows before the next checker snapshot removes
them from storage. The legacy GraphQL issue
types, `riskScore`, `critical`, `priorityUrgent` and ingress payloads are not
removed or repurposed. Console must not rely on these retired Issues for KEV or
Urgent indicators; a future indicator would need its own agreed consumer
contract. KEV alone is not evidence of external exposure.

The remaining SBOM producer uses v0s and is skipped if no backend is configured.
There is no source-selection flag and no fallback to v13s on an error.

API snapshots its synchronized application/job inventory, selects
those identities explicitly in batched `ListWorkloads` requests, and follows all
pages before generating issues. No findings or finding aggregates are fetched.
Each returned workload must match the current effective image reference.
Only explicit `NO_SBOM` creates one issue per workload. `SCANNED`, pending,
failed, unresolved, missing and stale records do not produce `MISSING_SBOM`.
An empty inventory does not become an unrestricted backend request.

**Snapshot replacement is intentional:** the checker retains its existing full
delete-and-insert behavior. A confirmed empty result removes old rows; source
errors and unknown coverage can also remove previous SBOM issues. Errors are
logged, partial RPC results are discarded, and unresolved coverage is logged.
There is no last-known-good retention or new transactional persistence layer.
Absence of a `MISSING_SBOM` issue therefore does not prove a successful scan.
Use v0s coverage fields to distinguish scanned, pending, failed and unresolved.
Other issue families retain their existing behavior.

Plain `ListWorkloads` does not provide an overview total count. Reaching the final
page does not prove every selected API workload is known to v0s: absent rows
remain unknown, never inferred `NO_SBOM`. Nil/malformed responses, conflicting
duplicates, continuation cycles and backend failures are reported as errors.
Collection is time-bounded, and inventory changes invalidate that run's result.
Verify the deployed backend honors selectors, image references, statuses and
pagination before deployment; fake tests do not establish this.

Deployment switches the SBOM source immediately. Stop/drain all old
issue-checker replicas before starting this version with `V0S_ENDPOINT`
configured. Older versions can recreate retired KEV rows and replace the
snapshot with v13s results. Do not overlap old and new checker versions.
Leader election alone is insufficient: leadership can move between versions.
Apply the same non-overlapping procedure when rolling back to an older binary;
that rollback also restores its retired KEV producers.

v0s automatically reanalyses stored SBOMs when its Trivy database changes.
Restarting v0s does not force reanalysis. No manual-reanalysis RPC is currently
available; Console must not present one as functional.

## Required rollout order

1. Publish and deploy backend support for ordering, shared current-workload/image
   selection, package-type facets, paginated groups, distinct totals and correct
   multiple-ID filtering. Verify actual server behavior.
2. Deploy additive API fields and explicit readiness information before removing
   the legacy endpoints. There is no implicit fallback between models.
3. Verify set and delete in a test
   environment, including that activity logging failures do not fail a
   successful assessment mutation.
4. Handle any old assessment import externally, including unmatched records and
   incompatible states. Any importer must not overwrite subsequent v0s writes.
5. Verify deployed v0s coverage and configure `V0S_ENDPOINT`. Use the
   non-overlapping deployment procedure above: this version retires both
   KEV-based issue producers and switches `MISSING_SBOM` directly to v0s.
6. Switch Console to the coherent v0s read/write flow. Stop depending on retired
   KEV issue types and remove their obsolete riskScore fragments together with
   legacy vulnerability fragments. GraphQL type removal remains separate work.
7. Remove the v13s client and GraphQL contract only after consumer migrations
   are deployed and verified. Confirm assessment migration and that legacy
   writes and synchronization have stopped. Keep rollback compatible with v0s
   assessment state; coordinate v13s service shutdown separately.

After removal, rolling Console back to a version that calls v13s GraphQL fields
also requires restoring a compatible API and v13s service. Rolling back does not
copy newer v0s assessments into v13s; preserve and explicitly reconcile
assessment state.

### Remaining cutover coordination

Merged changes are not evidence of deployment to every tenant. API
[#670](https://github.com/nais/api/pull/670) accepts workload overviews without
`total_count`; [nais/v0s#26](https://github.com/nais/v0s/pull/26) removes that field
and the deprecated workload-order shell, and optimizes vulnerability totals and
PageInfo probes. Retain the client-first rollout and rollback constraints above.
UNKNOWN ordering is already documented as first in ASC and last in DESC.

[nais/console-frontend#797](https://github.com/nais/console-frontend/pull/797)
uses `V0S_VULNERABILITIES_ENABLED` for direct assessment writes in Console.
Verify create/edit/delete against the API, which no longer has a separate write
flag. Do not use legacy writes as fallback for a v0s view.

CLI already consumes v0s findings, summaries and workload overviews through this
GraphQL contract. Keep those consumers compatible; source support does not by
itself establish CLI release adoption or completed user migration.

Before full cutover, explicitly decide and communicate the future of
`nais_workload_vulnerabilities`, `nais_workload_vulnerabilities_kev`,
`nais_workload_vulnerabilities_priority` and `nais_workload_risk_score`, including
count/suppression semantics and update delay. Do not silently redefine existing
alerts or reintroduce priority/risk score merely to preserve old metric names.
This coordination is separate from skipping unused findings pages.
