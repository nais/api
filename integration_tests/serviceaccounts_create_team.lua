local user = User.new("authenticated", "authenticated@example.com", "someid")
user:admin(true)

local teamSlug = "slug-team"

Test.gql("Create team service account as authenticated user", function(t)
	t.addHeader("x-user-email", user:email())

	t.query([[
		mutation {
			createServiceAccount(
				input: {
					name: "team-sa"
					description: "some description"
				}
			) {
				serviceAccount {
					id
					description
					roles {
						nodes {
							name
						}
					}
				}
			}
		}
	]])

	t.check {
		data = {
			createServiceAccount = {
				serviceAccount = {
					id = Save("saID"),
					description = "some description",
					roles = {
						nodes = {},
					},
				},
			},
		},
	}
end)

Test.gql("Create service account token", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			createServiceAccountToken(
				input: {
					serviceAccountID: "%s"
					name: "my-token"
					description: "some description"
				}
			) {
				secret
				serviceAccount {
					id
				}
			}
		}
	]], State.saID))

	t.check {
		data = {
			createServiceAccountToken = {
				secret = Save("token"),
				serviceAccount = {
					id = State.saID,
				},
			},
		},
	}
end)

local sa1HeaderValue = string.format("Bearer %s", State.token)

Test.gql("Create new team as service account without permission", function(t)
	t.addHeader("authorization", sa1HeaderValue)

	t.query(string.format([[
		mutation {
			createTeam(
				input: {
					slug: "%s"
					purpose: "some purpose"
					slackChannel: "#some-channel"
				}
			) {
				team {
					id
					slug
					purpose
					slackChannel
				}
			}
		}
	]], teamSlug))

	t.check {
		data = Null,
		errors = {
			{
				locations = NotNull(),
				message = Contains('"teams.create" permission'),
				path = { "createTeam" },
			},
		},
	}
end)

Test.gql("Assign team creator role to service account as admin", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			assignRoleToServiceAccount(
				input: {
					serviceAccountID: "%s"
					roleName: "Team creator"
				}
			) {
				serviceAccount {
					id
					roles {
						nodes {
							name
						}
					}
				}
			}
		}
	]], State.saID))

	t.check {
		data = {
			assignRoleToServiceAccount = {
				serviceAccount = {
					id = State.saID,
					roles = {
						nodes = {
							{
								name = "Team creator",
							},
						},
					},
				},
			},
		},
	}
end)

Test.gql("Create new team as service account", function(t)
	t.addHeader("authorization", sa1HeaderValue)

	t.query(string.format([[
		mutation {
			createTeam(
				input: {
					slug: "%s"
					purpose: "some purpose"
					slackChannel: "#some-channel"
				}
			) {
				team {
					id
					slug
					purpose
					slackChannel
				}
			}
		}
	]], teamSlug))

	t.check {
		data = {
			createTeam = {
				team = {
					id = NotNull(),
					slug = teamSlug,
					purpose = "some purpose",
					slackChannel = "#some-channel",
				},
			},
		},
	}
end)

Test.gql("Add team member without permission", function(t)
	t.addHeader("authorization", sa1HeaderValue)

	Helper.emptyPubSubTopic("topic")

	t.query(string.format([[
		mutation {
			addTeamMember(
				input: {
					teamSlug: "%s"
					userEmail: "authenticated@example.com"
					role: MEMBER
				}
			) {
				member {
					role
				}
			}
		}
	]], teamSlug))

	t.check {
		data = Null,
		errors = {
			{
				locations = NotNull(),
				message = Contains('"teams.members.manage" permission'),
				path = {
					"addTeamMember",
				},
			},
		},
	}
end)

Test.gql("Create a scoped roster management role", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			createAccessRole(input: {
				teamSlug: "%s"
				name: "Roster manager"
				description: "Manages team roster membership"
				permissions: ["teams.members.manage"]
			}) {
				role {
					id
				}
			}
		}
	]], teamSlug))

	t.check {
		data = {
			createAccessRole = {
				role = {
					id = Save("roleID"),
				},
			},
		},
	}
end)

Test.gql("Read the service account's team grant revision", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		{
			node(id: "%s") {
				... on ServiceAccount {
					accessGrants(filter: { teamSlug: "%s" }) {
						revision
					}
				}
			}
		}
	]], State.saID, teamSlug))

	t.check {
		data = {
			node = {
				accessGrants = {
					revision = Save("grantRevision"),
				},
			},
		},
	}
end)

Test.gql("Grant scoped roster management to the service account", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			setAccessGrants(input: {
				recipientID: "%s"
				teamSlug: "%s"
				expectedRevision: "%s"
				grants: [{ roleID: "%s" }]
			}) {
				recipient {
					... on ServiceAccount { id }
				}
			}
		}
	]], State.saID, teamSlug, State.grantRevision, State.roleID))

	t.check {
		data = {
			setAccessGrants = {
				recipient = {
					id = State.saID,
				},
			},
		},
	}
end)

Test.gql("Preflight confirms the scoped roster grant", function(t)
	t.addHeader("authorization", sa1HeaderValue)
	t.query(string.format([[
		{
			viewerAccess(checks: [{ permission: "teams.members.manage", teamSlug: "%s" }]) {
				allowed
				preview
			}
		}
	]], teamSlug))
	t.check {
		data = { viewerAccess = { { allowed = true, preview = false } } },
	}
end)

Test.gql("A delegated roster manager cannot add an Owner", function(t)
	t.addHeader("authorization", sa1HeaderValue)
	t.query(string.format([[
		mutation {
			addTeamMember(input: { teamSlug: "%s", userEmail: "%s", role: OWNER }) {
				member { role }
			}
		}
	]], teamSlug, user:email()))
	t.check {
		data = Null,
		errors = {
			{
				locations = NotNull(),
				message = Contains('"iam.bindings.manage_admins" permission'),
				path = { "addTeamMember" },
			},
		},
	}
end)

Test.gql("Add team member with correct permission", function(t)
	t.addHeader("authorization", sa1HeaderValue)

	Helper.emptyPubSubTopic("topic")

	t.query(string.format([[
		mutation {
			addTeamMember(
				input: {
					teamSlug: "%s"
					userEmail: "%s"
					role: MEMBER
				}
			) {
				member {
					role
				}
			}
		}
	]], teamSlug, user:email()))

	t.check {
		data = {
			addTeamMember = {
				member = {
					role = "MEMBER",
				},
			},
		},
	}
end)


Test.gql("A delegated roster manager cannot promote a Member to Owner", function(t)
	t.addHeader("authorization", sa1HeaderValue)
	t.query(string.format([[
		mutation {
			setTeamMemberRole(input: { teamSlug: "%s", userEmail: "%s", role: OWNER }) {
				member { role }
			}
		}
	]], teamSlug, user:email()))
	t.check {
		data = Null,
		errors = {
			{
				locations = NotNull(),
				message = Contains('"iam.bindings.manage_admins" permission'),
				path = { "setTeamMemberRole" },
			},
		},
	}
end)

Test.gql("Remove team member with correct permission", function(t)
	t.addHeader("authorization", sa1HeaderValue)

	t.query(string.format([[
		mutation {
			removeTeamMember(
				input: {
					teamSlug: "%s"
					userEmail: "%s"
				}
			) {
				team {
					members {
						nodes {
							role
						}
					}
				}
			}
		}
	]], teamSlug, user:email()))

	t.check {
		data = {
			removeTeamMember = {
				team = {
					members = {
						nodes = {},
					},
				},
			},
		},
	}
end)
