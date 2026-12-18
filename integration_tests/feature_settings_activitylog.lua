local admin = User.new("feature-admin", "feature-admin@example.com", "feature-admin")
admin:admin(true)
local viewer = User.new("feature-viewer", "feature-viewer@example.com", "feature-viewer")

local function save(t, revision)
	t.query(string.format([[
		mutation {
			updateStsConfiguration(input: {
				environment: "dev"
				revision: "%s"
				externalSubjectTokenIssuers: [{
					alias: "identity"
					issuerURL: "https://identity.example.com/private"
					discoveryURL: "https://oidc.example.com/.well-known/openid-configuration"
				}]
			}) { configuration { revision } }
		}
	]], revision))
end

Test.gql("Save STS settings without an available rollout target", function(t)
	t.addHeader("x-user-email", admin:email())
	save(t, "not-created")
	t.check {
		data = Null,
		errors = { {
			message = "Issuer settings were saved, but the STS rollout could not be started. Reload to see the saved settings and contact the Nais team to apply them.",
			path = { "updateStsConfiguration" },
			locations = NotNull(),
		} },
	}

	t.query [[
		{ admin { stsConfiguration(environment: "dev") {
			revision
			externalSubjectTokenIssuers { alias issuerURL discoveryURL }
		} } }
	]]
	t.check {
		data = { admin = { stsConfiguration = {
			revision = Save("stsRevision"),
			externalSubjectTokenIssuers = { {
				alias = "identity",
				issuerURL = "https://identity.example.com/private",
				discoveryURL = "https://oidc.example.com/.well-known/openid-configuration",
			} },
		} } },
	}

	-- An unchanged save neither requests a rollout nor writes another activity entry.
	save(t, State.stsRevision)
	t.check { data = { updateStsConfiguration = { configuration = { revision = State.stsRevision } } } }
end)

Test.gql("Tenant activity records the added issuer and discovery URLs", function(t)
	t.addHeader("x-user-email", viewer:email())
	t.query [[
		{
			activityLog(first: 10, filter: {activityTypes: [FEATURE_SETTINGS_UPDATED]}) {
				nodes {
					__typename actor environmentName resourceType resourceName teamSlug
					... on FeatureSettingsUpdatedActivityLogEntry {
						data { updatedFields { field oldValue newValue } }
					}
				}
				pageInfo { totalCount }
			}
		}
	]]
	t.check {
		data = {
			activityLog = {
				nodes = { {
					__typename = "FeatureSettingsUpdatedActivityLogEntry",
					actor = admin:email(),
					environmentName = "dev",
					resourceType = "FEATURE_SETTINGS",
					resourceName = "STS",
					teamSlug = Null,
					data = {
						updatedFields = { {
							field = "externalSubjectTokenIssuers.identity",
							oldValue = Null,
							newValue = "https://identity.example.com/private",
						}, {
							field = "externalSubjectTokenIssuers.identity[discoveryURL]",
							oldValue = Null,
							newValue = "https://oidc.example.com/.well-known/openid-configuration",
						} },
					},
				} },
				pageInfo = { totalCount = 1 },
			},
		},
	}
end)
