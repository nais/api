Config.V0s = true
local member = User.new()
local outsider = User.new()
local team = Team.new("v0s-overview", "CVE navigation", "#v0s")
team:addMember(member)
local otherTeam = Team.new("v0s-team", "Other workloads", "#v0s")
local paginationViewer = User.new()
team:addMember(paginationViewer)
otherTeam:addMember(paginationViewer)
Team.new("v0s-nonmember", "Outside the viewer's teams", "#v0s")
Helper.readK8sResources("k8s_resources/v0s_overview")
Helper.readK8sResources("k8s_resources/v0s")

local metadata = [[{environments: ["dev"], labels: [
	{key: "group", value: "core"}, {key: "present"}, {key: "empty", value: ""}
]}]]
local globalMetadata = [[{teamScope: {memberOfViewer: true}, environments: ["dev"], labels: [
	{key: "group", value: "core"}, {key: "present"}, {key: "empty", value: ""}
]}]]
local findings = [[{vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "npm",
	severities: [HIGH, CRITICAL], onlyWithFix: true, onlyKnownExploited: true, suppressed: INCLUDE}]]
local globalFilter = globalMetadata:sub(1, -2) .. "," .. findings:sub(2)
local teamFilter = metadata:sub(1, -2) .. "," .. findings:sub(2)
local coverage = { totalWorkloads = 8, scanned = 3, pending = 2, noSbom = 1, failed = 1, unresolvedImage = 1 }
local filterFacetFields = [[
	facets {
		affectedWorkloadEnvironments { value count }
		assessmentStatus { assessed unassessed }
		severityOptions { unknown low medium high critical }
		fixAvailability { withFix withoutFix }
	}
]]
local fields = [[
	nodes { vulnerabilityIdentifier }
	pageInfo { totalCount }
	facets { countsBySeverity { high critical } packageTypes { value count } }
	summary { findingCount uniqueVulnerabilityCount affectedWorkloadCount
		countsBySeverity { critical high }
		coverage { totalWorkloads scanned pending noSbom failed unresolvedImage } }
	vulnerabilities(first: 1) {
		nodes { vulnerabilityIdentifier findingCount affectedWorkloadCount }
		pageInfo { totalCount }
	}
	affectedWorkloads(first: 1) {
		nodes {
			id name __typename
			vulnerabilityFindings(filter: {vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "npm", suppressed: INCLUDE}) {
				nodes { vulnerabilityIdentifier packageKey suppression { state } }
			}
		}
		pageInfo { totalCount hasNextPage endCursor }
		facets { vulnerabilityCoverage { totalWorkloads scanned pending noSbom failed unresolvedImage } }
	}
]]

Test.gql("Team security sorting shares v0s summary values and binds the cursor", function(t)
	t.addHeader("x-user-email", member:email())
	local filter = [[{teamScope: {teamSlugs: ["v0s-overview", "v0s-team"]}, hasWorkloads: true}]]
	local function query(direction, cursor, selection)
		t.query(string.format([[{
			teams(first: 1 %s, orderBy: {field: UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES, direction: %s}, filter: %s) {
				nodes { slug vulnerabilityFindings { summary { knownExploitedVulnerabilityCount } } }
				pageInfo { totalCount endCursor hasNextPage }
			}
		}]], cursor, direction, selection))
	end
	query("DESC", "", filter)
	t.check { data = { teams = {
		nodes = { { slug = "v0s-overview", vulnerabilityFindings = { summary = { knownExploitedVulnerabilityCount = 3 } } } },
		pageInfo = { totalCount = 2, endCursor = Save("team_security_cursor"), hasNextPage = true },
	} } }
	local after = ', after: "' .. State.team_security_cursor .. '"'
	query("DESC", after, filter)
	t.check { data = { teams = {
		nodes = { { slug = "v0s-team", vulnerabilityFindings = { summary = { knownExploitedVulnerabilityCount = 1 } } } },
		pageInfo = { totalCount = 2, endCursor = NotNull(), hasNextPage = false },
	} } }
	for _, case in ipairs({
		{ "ASC",  filter },
		{ "DESC", [[{teamScope: {memberOfViewer: true}, hasWorkloads: true}]] },
	}) do
		query(case[1], after, case[2])
		t.check { data = Null, errors = { {
			message = "Cursor does not belong to this team ordering or selection; restart without a cursor",
			path = { "teams" }, locations = NotNull(),
		} } }
	end
end)

Test.gql("Team security cursors track live ranking and support backward paging", function(t)
	local filter = [[{teamScope: {memberOfViewer: true}}]]
	local function query(arguments, order)
		t.query(string.format([[{
			teams(%s, filter: %s %s) {
				edges { cursor node { slug vulnerabilityFindings { summary { knownExploitedVulnerabilityCount } } } }
				pageInfo { startCursor endCursor totalCount hasPreviousPage hasNextPage pageStart pageEnd }
			}
		}]], arguments, filter, order))
	end
	local function checkPage(slug, kev, cursor, position)
		t.check { data = { teams = {
			edges = { { cursor = cursor, node = { slug = slug, vulnerabilityFindings = {
				summary = { knownExploitedVulnerabilityCount = kev },
			} } } },
			pageInfo = {
				startCursor = cursor, endCursor = cursor, totalCount = 2,
				hasPreviousPage = position == 2, hasNextPage = position == 1,
				pageStart = position, pageEnd = position,
			},
		} } }
	end
	local function checkError(message)
		t.check { data = Null, errors = { { message = message, path = { "teams" }, locations = NotNull() } } }
	end
	local function after(cursor)
		return string.format('first: 1, after: "%s"', cursor)
	end
	local function before(cursor)
		return string.format('last: 1, before: "%s"', cursor)
	end
	local invalid = "Cursor does not belong to this team ordering or selection; restart without a cursor"
	local offsetError = "Keyset cursors cannot be used with offset pagination"
	local asc = ", orderBy: {field: UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES, direction: ASC}"
	local desc = ", orderBy: {field: UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES, direction: DESC}"
	local slugOrder = ", orderBy: {field: SLUG, direction: ASC}"

	t.addHeader("x-user-email", paginationViewer:email())
	query("first: 1", desc)
	checkPage("v0s-overview", 3, Save("team_rank_desc_first"), 1)
	local first = State.team_rank_desc_first
	query(after(first), desc)
	checkPage("v0s-team", 1, Save("team_rank_desc_second"), 2)
	local second = State.team_rank_desc_second
	query(before(second), desc)
	checkPage("v0s-overview", 3, first, 1)
	query(before(first), desc)
	t.check { data = { teams = {
		edges = {},
		pageInfo = {
			startCursor = Null, endCursor = Null, totalCount = 2,
			hasPreviousPage = false, hasNextPage = true, pageStart = 0, pageEnd = 0,
		},
	} } }

	query(after(first), slugOrder)
	checkError(offsetError)
	query(before(second), "")
	checkError(offsetError)
	query("first: 1", slugOrder)
	checkPage("v0s-overview", 3, Save("team_slug_first"), 1)
	query(after(State.team_slug_first), "")
	checkPage("v0s-team", 1, NotNull(), 2)
	query(after(State.team_slug_first), desc)
	checkError("Invalid cursor for this team ordering; restart without a cursor")

	query("first: 1", asc)
	checkPage("v0s-team", 1, Save("team_rank_asc_first"), 1)
	local ascFirst = State.team_rank_asc_first
	query(after(ascFirst), asc)
	checkPage("v0s-overview", 3, Save("team_rank_asc_second"), 2)
	local ascSecond = State.team_rank_asc_second

	local keys = {
		[[{environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/first", vulnerabilityIdentifier: "CVE-shared"}]],
		[[{environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/second", vulnerabilityIdentifier: "CVE-shared"}]],
		[[{environment: "dev", workload: "zeta", imageName: "repo/dev/zeta", packageKey: "pkg:npm/first", vulnerabilityIdentifier: "CVE-shared"}]],
		[[{environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:golang/example", vulnerabilityIdentifier: "CVE-go"}]],
	}
	local items = {}
	for _, key in ipairs(keys) do
		table.insert(items, string.format('{key: %s, state: ACCEPTED_RISK, reason: "Pagination test"}', key))
	end
	t.query(string.format([[mutation {
		setVulnerabilitySuppressions(input: {team: "v0s-overview", items: [%s]}) { suppressions { packageKey } }
	}]], table.concat(items, ",")))
	local packages = {
		{ packageKey = "pkg:npm/first" }, { packageKey = "pkg:npm/second" },
		{ packageKey = "pkg:npm/first" }, { packageKey = "pkg:golang/example" },
	}
	t.check { data = { setVulnerabilitySuppressions = { suppressions = packages } } }

	query(after(first), desc)
	checkPage("v0s-team", 1, second, 2)
	query(before(second), desc)
	checkPage("v0s-overview", 1, first, 1)
	query(after(ascFirst), asc)
	checkError(invalid)
	query(before(ascSecond), asc)
	checkError(invalid)
	query("first: 1", asc)
	checkPage("v0s-overview", 1, Save("team_rank_restarted"), 1)
	query(after(State.team_rank_restarted), asc)
	checkPage("v0s-team", 1, NotNull(), 2)

	t.query(string.format([[mutation {
		deleteVulnerabilitySuppressions(input: {team: "v0s-overview", keys: [%s]}) { deleted { packageKey } }
	}]], table.concat(keys, ",")))
	t.check { data = { deleteVulnerabilitySuppressions = { deleted = packages } } }
end)

Test.gql("Team security cursors reject a different resolved membership selection", function(t)
	t.addHeader("x-user-email", member:email())
	t.query(string.format([[{
		teams(first: 1, after: "%s", filter: {teamScope: {memberOfViewer: true}},
			orderBy: {field: UNIQUE_KNOWN_EXPLOITED_VULNERABILITIES, direction: ASC}) { nodes { slug } }
	}]], State.team_rank_asc_first))
	t.check { data = Null, errors = { {
		message = "Cursor does not belong to this team ordering or selection; restart without a cursor",
		path = { "teams" }, locations = NotNull(),
	} } }
end)

local function selectionResult()
	return {
		nodes = { { vulnerabilityIdentifier = "CVE-shared" } },
		pageInfo = { totalCount = 3 },
		facets = { countsBySeverity = { high = 1, critical = 2 }, packageTypes = { { value = "npm", count = 3 } } },
		summary = {
			findingCount = 3,
			uniqueVulnerabilityCount = 1,
			affectedWorkloadCount = 2,
			countsBySeverity = { critical = 1, high = 0 },
			coverage = coverage,
		},
		vulnerabilities = {
			nodes = { { vulnerabilityIdentifier = "CVE-shared", findingCount = 3, affectedWorkloadCount = 2 } },
			pageInfo = { totalCount = 1 },
		},
		affectedWorkloads = {
			nodes = { {
				id = Save("cve_alpha_id"),
				name = "alpha",
				__typename = "Application",
				vulnerabilityFindings = {
					nodes = {
						{ vulnerabilityIdentifier = "CVE-shared", packageKey = "pkg:npm/first",  suppression = Null },
						{ vulnerabilityIdentifier = "CVE-shared", packageKey = "pkg:npm/second", suppression = Null },
					},
				},
			} },
			pageInfo = { totalCount = 2, hasNextPage = true, endCursor = Save("cve_workload_cursor") },
			facets = { vulnerabilityCoverage = coverage },
		},
	}
end

Test.gql("My teams selects the full CVE flow, including package facets and affected workloads", function(t)
	t.addHeader("x-user-email", member:email())
	t.query(string.format([[{
		vulnerability(identifier: "GHSA-shared") { identifier }
		vulnerabilityFindings(first: 1, filter: %s) { %s }
	}]], globalFilter, fields))
	t.check { data = { vulnerability = { identifier = "CVE-shared" }, vulnerabilityFindings = selectionResult() } }
	local globalCursor = State.cve_workload_cursor
	local alphaID = State.cve_alpha_id

	t.query(string.format([[{
		team(slug: "v0s-overview") {
			vulnerabilityFindings(first: 1, filter: %s) { %s }
		}
	}]], teamFilter, fields))
	t.check { data = { team = { vulnerabilityFindings = selectionResult() } } }
	assert(State.cve_alpha_id == alphaID, "workload identity changed with scope")

	t.query(string.format([[{
		vulnerabilityFindings(first: 1, filter: %s,
			orderBy: {field: IDENTIFIER, direction: DESC}) {
			affectedWorkloads(first: 1, after: "%s") {
				nodes { id name __typename }
				pageInfo { totalCount hasNextPage hasPreviousPage startCursor }
			}
		}
	}]], globalFilter, globalCursor))
	t.check { data = { vulnerabilityFindings = { affectedWorkloads = {
		nodes = { { id = Save("cve_zeta_id"), name = "zeta", __typename = "Job" } },
		pageInfo = { totalCount = 2, hasNextPage = false, hasPreviousPage = true, startCursor = Save("cve_zeta_cursor") },
	} } } }
	assert(State.cve_zeta_id ~= alphaID, "different workloads shared an identity")

	t.query(string.format([[{
		vulnerabilityFindings(filter: %s) {
			affectedWorkloads(last: 20, before: "%s") {
				nodes { id name __typename }
				pageInfo { totalCount hasNextPage hasPreviousPage pageStart pageEnd endCursor }
				facets { vulnerabilityCoverage { totalWorkloads scanned pending noSbom failed unresolvedImage } }
			}
		}
	}]], globalFilter, State.cve_zeta_cursor))
	t.check { data = { vulnerabilityFindings = { affectedWorkloads = {
		nodes = { { id = alphaID, name = "alpha", __typename = "Application" } },
		pageInfo = { totalCount = 2, hasNextPage = true, hasPreviousPage = false, pageStart = 1, pageEnd = 1, endCursor = globalCursor },
		facets = { vulnerabilityCoverage = coverage },
	} } } }

	t.query(string.format([[{
		vulnerabilityFindings(filter: {%s, vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "golang"}) {
			affectedWorkloads(after: "%s") { nodes { name } }
		}
	}]], globalMetadata:sub(2, -2), globalCursor))
	t.check { data = Null, errors = { {
		message = "Cursor does not belong to this vulnerability selection",
		path = { "vulnerabilityFindings", "affectedWorkloads" }, locations = NotNull(),
	} } }

	t.query(string.format([[{
		vulnerabilityFindings(filter: {
			teamScope: {memberOfViewer: true}, environments: ["dev"],
			labels: [{key: "group", value: "core"}, {key: "present"}]
			%s
		}) {
			affectedWorkloads(after: "%s") { nodes { name } }
		}
	}]], findings:sub(2, -2), globalCursor))
	t.check { data = Null, errors = { {
		message = "Cursor does not belong to this vulnerability selection",
		path = { "vulnerabilityFindings", "affectedWorkloads" }, locations = NotNull(),
	} } }
end)

Test.gql("My teams without memberships and explicit empty selections stay empty", function(t)
	t.addHeader("x-user-email", outsider:email())
	t.query(string.format([[{
		vulnerabilityFindings(filter: %s) {
			nodes { vulnerabilityIdentifier } pageInfo { totalCount }
			vulnerabilities { nodes { vulnerabilityIdentifier } pageInfo { totalCount } }
			facets { packageTypes { value count } countsBySeverity { critical } }
			summary { findingCount affectedWorkloadCount coverage { totalWorkloads } }
			affectedWorkloads { nodes { name } pageInfo { totalCount } facets { vulnerabilityCoverage { totalWorkloads } } }
			%s
		}
		explicitEmpty: vulnerabilityFindings(filter: {teamScope: {teamSlugs: []}}) {
			affectedWorkloads { nodes { name } pageInfo { totalCount } }
		}
		noLabels: vulnerabilityFindings(filter: {labels: [{key: "absent"}]}) {
			affectedWorkloads { nodes { name } pageInfo { totalCount } }
		}
	}]], globalFilter, filterFacetFields))
	local empty = { nodes = {}, pageInfo = { totalCount = 0 } }
	t.check { data = {
		vulnerabilityFindings = {
			nodes = {}, pageInfo = { totalCount = 0 }, vulnerabilities = empty,
			summary = { findingCount = 0, affectedWorkloadCount = 0, coverage = { totalWorkloads = 0 } },
			affectedWorkloads = { nodes = {}, pageInfo = { totalCount = 0 }, facets = { vulnerabilityCoverage = { totalWorkloads = 0 } } },
			facets = {
				packageTypes = {}, countsBySeverity = { critical = 0 },
				affectedWorkloadEnvironments = {},
				assessmentStatus = { assessed = 0, unassessed = 0 },
				severityOptions = { unknown = 0, low = 0, medium = 0, high = 0, critical = 0 },
				fixAvailability = { withFix = 0, withoutFix = 0 },
			},
		},
		explicitEmpty = { affectedWorkloads = empty }, noLabels = { affectedWorkloads = empty },
	} }
end)

Test.gql("Global explicit teams and membership are a union intersected with metadata", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[{
		vulnerabilityFindings(filter: {
			teamScope: {memberOfViewer: true, teamSlugs: ["v0s-team"]},
			environments: ["dev"], labels: [{key: "group", value: "core"}]
			vulnerabilityIdentifiers: ["CVE-shared"], onlyWithFix: true
		}) {
			affectedWorkloads { nodes { name } pageInfo { totalCount } }
		}
		unrestricted: vulnerabilityFindings(filter: {vulnerabilityIdentifiers: ["CVE-1"]}) {
			affectedWorkloads { nodes { name } pageInfo { totalCount } }
		}
	}]]
	t.check { data = {
		vulnerabilityFindings = { affectedWorkloads = { nodes = { { name = "alpha" }, { name = "zeta" } }, pageInfo = { totalCount = 2 } } },
		unrestricted = { affectedWorkloads = { nodes = { { name = "app" } }, pageInfo = { totalCount = 1 } } },
	} }
end)

Test.gql("Fix facet includes findings without a fix even when onlyWithFix is selected", function(t)
	t.addHeader("x-user-email", member:email())
	local filter = [[environments: ["dev"], vulnerabilityIdentifiers: ["CVE-1", "CVE-2"],
		packageType: "npm", onlyWithFix: true, suppressed: EXCLUDE]]
	t.query(string.format([[{
		vulnerabilityFindings(filter: {%s, teamScope: {teamSlugs: ["v0s-team"]}}) {
			%s
		}
		team(slug: "v0s-team") {
			vulnerabilityFindings(filter: {%s, severities: [HIGH]}) {
				%s
			}
		}
	}]], filter, filterFacetFields, filter, filterFacetFields))
	t.check { data = {
		vulnerabilityFindings = { facets = {
			affectedWorkloadEnvironments = { { value = "dev", count = 1 } },
			assessmentStatus = { assessed = 0, unassessed = 1 },
			severityOptions = { unknown = 0, low = 0, medium = 0, high = 0, critical = 1 },
			fixAvailability = { withFix = 1, withoutFix = 1 },
		} },
		team = { vulnerabilityFindings = { facets = {
			affectedWorkloadEnvironments = {},
			assessmentStatus = { assessed = 0, unassessed = 0 },
			severityOptions = { unknown = 0, low = 0, medium = 0, high = 0, critical = 1 },
			fixAvailability = { withFix = 0, withoutFix = 1 },
		} } },
	} }
end)

local alphaKeys = [[
	{environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/first", vulnerabilityIdentifier: "CVE-shared"},
	{environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/second", vulnerabilityIdentifier: "CVE-shared"}
]]

Test.gql("Existing batch assessments are reflected in affected rows and full-selection counts", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[mutation {
		setVulnerabilitySuppressions(input: {team: "v0s-overview", items: [
			{key: {environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/first", vulnerabilityIdentifier: "CVE-shared"},
				state: ACCEPTED_RISK, reason: "reviewed"},
			{key: {environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/second", vulnerabilityIdentifier: "CVE-shared"},
				state: ACCEPTED_RISK, reason: "reviewed"}
		]}) { suppressions { packageKey state } }
	}]]
	t.check { data = { setVulnerabilitySuppressions = { suppressions = {
		{ packageKey = "pkg:npm/first",  state = "ACCEPTED_RISK" },
		{ packageKey = "pkg:npm/second", state = "ACCEPTED_RISK" },
	} } } }

	for _, mode in ipairs({ "ONLY", "EXCLUDE", "INCLUDE", "" }) do
		t.query(string.format([[{
			vulnerabilityFindings(first: 1,
				filter: {%s, vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "npm" %s}) {
				summary { findingCount affectedWorkloadCount coverage { totalWorkloads } }
				affectedWorkloads { nodes { name } pageInfo { totalCount } }
				%s
			}
		}]], globalMetadata:sub(2, -2), mode == "" and "" or ", suppressed: " .. mode, filterFacetFields))
		local names = { { name = "alpha" }, { name = "zeta" } }
		local count = 3
		if mode == "ONLY" then
			names, count = { { name = "alpha" } }, 2
		elseif mode ~= "INCLUDE" then
			names, count = { { name = "zeta" } }, 1
		end
		t.check { data = { vulnerabilityFindings = {
			summary = { findingCount = count, affectedWorkloadCount = #names, coverage = { totalWorkloads = 8 } },
			affectedWorkloads = { nodes = names, pageInfo = { totalCount = #names } },
			facets = {
				affectedWorkloadEnvironments = { { value = "dev", count = #names } },
				assessmentStatus = { assessed = 2, unassessed = 1 },
				severityOptions = { unknown = 0, low = 0, medium = 0,
					high = (mode == "ONLY" or mode == "INCLUDE") and 1 or 0,
					critical = mode == "INCLUDE" and 2 or 1 },
				fixAvailability = { withFix = count, withoutFix = 0 },
			},
		} } }
	end

	local filter = metadata:sub(2, -2) .. [[,
		vulnerabilityIdentifiers: ["GHSA-shared", "CVE-outside"], packageType: "npm",
		severities: [CRITICAL], onlyWithFix: true, suppressed: INCLUDE
	]]
	local facets = {
		affectedWorkloadEnvironments = { { value = "dev", count = 2 }, { value = "staging", count = 1 } },
		assessmentStatus = { assessed = 1, unassessed = 1 },
		severityOptions = { unknown = 0, low = 0, medium = 0, high = 1, critical = 2 },
		fixAvailability = { withFix = 2, withoutFix = 0 },
	}
	t.query(string.format([[{
		team(slug: "v0s-overview") {
			vulnerabilityFindings(first: 1, filter: {%s}) {
				pageInfo { endCursor }
				affectedWorkloads(first: 1) { nodes { name } pageInfo { endCursor } }
				facets { countsBySeverity { high critical } }
				%s
			}
		}
	}]], filter, filterFacetFields))
	local firstPageFacets = {
		affectedWorkloadEnvironments = facets.affectedWorkloadEnvironments,
		assessmentStatus = facets.assessmentStatus,
		severityOptions = facets.severityOptions,
		fixAvailability = facets.fixAvailability,
		countsBySeverity = { high = 0, critical = 2 },
	}
	t.check { data = { team = { vulnerabilityFindings = {
		pageInfo = { endCursor = Save("facet_finding_cursor") },
		affectedWorkloads = { nodes = { { name = "alpha" } }, pageInfo = { endCursor = Save("facet_workload_cursor") } },
		facets = firstPageFacets,
	} } } }

	t.query(string.format([[{
		vulnerabilityFindings(first: 10, filter: {%s, teamScope: {memberOfViewer: true}}) { %s }
		team(slug: "v0s-overview") {
			vulnerabilityFindings(first: 10, after: "%s", filter: {%s}) {
				nodes { vulnerabilityIdentifier }
				affectedWorkloads(first: 10, after: "%s") { nodes { name } }
				%s
			}
		}
	}]], filter, filterFacetFields, State.facet_finding_cursor, filter, State.facet_workload_cursor, filterFacetFields))
	t.check { data = {
		vulnerabilityFindings = { facets = facets },
		team = { vulnerabilityFindings = {
			nodes = { { vulnerabilityIdentifier = "CVE-shared" } },
			affectedWorkloads = { nodes = { { name = "zeta" } } },
			facets = facets,
		} },
	} }

	t.query(string.format([[{
		vulnerabilityFindings(first: 1,
			filter: {%s, vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "npm", suppressed: INCLUDE}) {
			affectedWorkloads { nodes {
				name
				suppressed: vulnerabilityOverview(filter: {vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "npm", suppressed: ONLY}) { findingCount }
				active: vulnerabilityOverview(filter: {vulnerabilityIdentifiers: ["GHSA-shared"], packageType: "npm", suppressed: EXCLUDE}) { findingCount }
			} }
		}
	}]], globalMetadata:sub(2, -2)))
	t.check { data = { vulnerabilityFindings = { affectedWorkloads = { nodes = {
		{ name = "alpha", suppressed = { findingCount = 2 }, active = { findingCount = 0 } },
		{ name = "zeta",  suppressed = { findingCount = 0 }, active = { findingCount = 1 } },
	} } } } }

	t.query [[mutation {
		setVulnerabilitySuppressions(input: {team: "v0s-overview", items: [{
			key: {environment: "dev", workload: "alpha", imageName: "repo/dev/alpha", packageKey: "pkg:npm/first", vulnerabilityIdentifier: "CVE-shared"},
			state: FALSE_POSITIVE, reason: "Reviewed again"
		}]}) { suppressions { packageKey state } }
	}]]
	t.check { data = { setVulnerabilitySuppressions = { suppressions = {
		{ packageKey = "pkg:npm/first", state = "FALSE_POSITIVE" },
	} } } }

	t.query [[{
		team(slug: "v0s-overview") { environment(name: "dev") { workload(name: "alpha") {
			vulnerabilityFindings(filter: {vulnerabilityIdentifiers: ["CVE-shared"], suppressed: INCLUDE}) {
				nodes { packageKey image { name } suppression { state reason vulnerability { identifier } } }
			}
		} } }
	}]]
	t.check { data = { team = { environment = { workload = { vulnerabilityFindings = { nodes = {
		{ packageKey = "pkg:npm/first", image = { name = "repo/dev/alpha" },
			suppression = { state = "FALSE_POSITIVE", reason = "Reviewed again", vulnerability = { identifier = "CVE-shared" } } },
		{ packageKey = "pkg:npm/second", image = { name = "repo/dev/alpha" },
			suppression = { state = "ACCEPTED_RISK", reason = "reviewed", vulnerability = { identifier = "CVE-shared" } } },
	} } } } } } }

	t.query(string.format([[mutation {
		deleteVulnerabilitySuppressions(input: {team: "v0s-overview", keys: [%s]}) { deleted { packageKey } }
	}]], alphaKeys))
	t.check { data = { deleteVulnerabilitySuppressions = { deleted = {
		{ packageKey = "pkg:npm/first" }, { packageKey = "pkg:npm/second" },
	} } } }
	t.query(string.format([[{
		vulnerabilityFindings(filter: {%s, vulnerabilityIdentifiers: ["CVE-shared"]}) {
			affectedWorkloads { nodes { name } pageInfo { totalCount } }
		}
	}]], globalMetadata:sub(2, -2)))
	t.check { data = { vulnerabilityFindings = { affectedWorkloads = {
		nodes = { { name = "alpha" }, { name = "zeta" } }, pageInfo = { totalCount = 2 },
	} } } }
end)
