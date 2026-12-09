local teamSlug = "slug-1"
local user = User.new("original_user", "orig@team.com", "o")

local memberToAdd = User.new("member", "member@team.com", "3")
local ownerToAdd = User.new("owner", "owner@team.com", "4")

Test.gql("Create team", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			createTeam(
				input: {
					slug: "%s",
					purpose: "some purpose",
					slackChannel: "#channel"
				}
			) {
				team {
					slug
				}
			}
		}
	]], teamSlug))

	t.check {
		data = {
			createTeam = {
				team = {
					slug = teamSlug,
				},
			},
		},
	}
end)

Test.gql("Change membership type for a user that is not a member", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			setTeamMembershipType(
				input: {
					teamSlug: "%s",
					userEmail: "%s",
					membershipType: MEMBER
				}
			) {
				member {
					membershipType
				}
			}
		}
	]], teamSlug, memberToAdd:email()))

	t.check {
		data = Null,
		errors = {
			{
				locations = NotNull(),
				message = "User is not a member of the team.",
				path = {
					"setTeamMembershipType",
				},
			},
		},
	}
end)

Test.gql("Add user that does not exist", function(t)
	t.addHeader("x-user-email", user:email())

	Helper.emptyPubSubTopic("topic")

	t.query(string.format([[
		mutation {
			addTeamMember(
				input: {
					teamSlug: "%s"
					userEmail: "userthatdoesnotexist@example.com"
					membershipType: MEMBER
				}
			) {
				member {
					membershipType
				}
			}
		}
	]], teamSlug))

	t.check {
		data = Null,
		errors = {
			{
				locations = NotNull(),
				message = "The specified user was not found.",
				path = {
					"addTeamMember",
				},
			},
		},
	}
end)

Test.gql("Add member", function(t)
	t.addHeader("x-user-email", user:email())

	Helper.emptyPubSubTopic("topic")

	t.query(string.format([[
		mutation {
			addTeamMember(
				input: {
					teamSlug: "%s"
					userEmail: "%s"
					membershipType: MEMBER
				}
			) {
				member {
					membershipType
					team {
						activityLog(first: 5) {
							nodes {
								__typename
								message
								actor
								resourceType
								resourceName
								... on TeamMemberAddedActivityLogEntry {
									data {
										membershipType
										userEmail
										userID
									}
								}
							}
						}
					}
				}
			}
		}
	]], teamSlug, memberToAdd:email()))

	t.check {
		data = {
			addTeamMember = {
				member = {
					membershipType = "MEMBER",
					team = {
						activityLog = {
							nodes = {
								{
									__typename = "TeamMemberAddedActivityLogEntry",
									message = "Add member",
									actor = user:email(),
									resourceType = "TEAM",
									resourceName = teamSlug,
									data = {
										membershipType = "MEMBER",
										userEmail = memberToAdd:email(),
										userID = NotNull(),
									},
								},
								{
									__typename = "TeamCreatedActivityLogEntry",
									message = "Created team",
									actor = user:email(),
									resourceType = "TEAM",
									resourceName = teamSlug,
								},
							},
						},
					},
				},
			},
		},
	}
end)

Test.pubsub("Check if pubsub message was sent", function(t)
	t.check("topic", {
		attributes = {
			CorrelationID = NotNull(),
			EventType = "EVENT_TEAM_UPDATED",
		},
		data = {
			slug = teamSlug,
		},
	})
end)

Test.gql("Change team membership type using the legacy CLI mutation", function(t)
	t.addHeader("x-user-email", user:email())

	Helper.emptyPubSubTopic("topic")

	t.query(string.format([[
		mutation {
			setTeamMemberRole(
				input: {
					teamSlug: "%s",
					userEmail: "%s",
					role: OWNER
				}
			) {
				member {
					role
					membershipType
					team {
						activityLog(first: 5) {
							nodes {
								__typename
								message
								actor
								resourceType
								resourceName
								... on TeamMembershipTypeChangedActivityLogEntry {
									data {
										membershipType
										userEmail
										userID
									}
								}
							}
						}
					}
				}
			}
		}
	]], teamSlug, memberToAdd:email()))

	t.check {
		data = {
			setTeamMemberRole = {
				member = {
					role = "OWNER",
					membershipType = "OWNER",
					team = {
						activityLog = {
							nodes = {
								{
									__typename = "TeamMembershipTypeChangedActivityLogEntry",
									message = "Changed membership type",
									actor = user:email(),
									resourceType = "TEAM",
									resourceName = teamSlug,
									data = {
										membershipType = "OWNER",
										userEmail = memberToAdd:email(),
										userID = NotNull(),
									},
								},
								{
									__typename = "TeamMemberAddedActivityLogEntry",
									message = "Add member",
									actor = user:email(),
									resourceType = "TEAM",
									resourceName = teamSlug,
								},
								{
									__typename = "TeamCreatedActivityLogEntry",
									message = "Created team",
									actor = user:email(),
									resourceType = "TEAM",
									resourceName = teamSlug,
								},
							},
						},
					},
				},
			},
		},
	}
end)

Test.pubsub("Check if pubsub message was sent after membership type changed", function(t)
	t.check("topic", {
		attributes = {
			CorrelationID = NotNull(),
			EventType = "EVENT_TEAM_UPDATED",
		},
		data = {
			slug = teamSlug,
		},
	})
end)

Test.gql("Add owner using the legacy CLI input", function(t)
	t.addHeader("x-user-email", user:email())

	t.query(string.format([[
		mutation {
			addTeamMember(
				input: {
					teamSlug: "%s"
					userEmail: "%s"
					role: OWNER
				}
			) {
				member {
					role
					membershipType
					team {
						members {
							nodes {
								role
								user {
									email
									name
								}
							}
						}
					}
				}
			}
		}
	]], teamSlug, ownerToAdd:email()))

	t.check {
		data = {
			addTeamMember = {
				member = {
					role = "OWNER",
					membershipType = "OWNER",
					team = {
						members = {
							nodes = {
								{
									role = "OWNER",
									user = {
										email = memberToAdd:email(),
										name = memberToAdd:name(),
									},
								},
								{
									role = "OWNER",
									user = {
										email = user:email(),
										name = user:name(),
									},
								},
								{
									role = "OWNER",
									user = {
										email = ownerToAdd:email(),
										name = ownerToAdd:name(),
									},
								},
							},
						},
					},
				},
			},
		},
	}
end)

Test.gql("Remove owner", function(t)
	t.addHeader("x-user-email", user:email())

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
							user {
								email
								name
							}
						}
					}
					activityLog(first: 5) {
						nodes {
							__typename
							message
							actor
							resourceType
							resourceName
							... on TeamMemberRemovedActivityLogEntry {
								data {
									userEmail
									userID
								}
							}
						}
					}
				}
			}
		}
	]], teamSlug, ownerToAdd:email()))

	t.check {
		data = {
			removeTeamMember = {
				team = {
					members = {
						nodes = {
							{
								role = "OWNER",
								user = {
									email = memberToAdd:email(),
									name = memberToAdd:name(),
								},
							},
							{
								role = "OWNER",
								user = {
									email = user:email(),
									name = user:name(),
								},
							},
						},
					},
					activityLog = {
						nodes = {
							{
								__typename = "TeamMemberRemovedActivityLogEntry",
								message = "Remove member",
								actor = user:email(),
								resourceType = "TEAM",
								resourceName = teamSlug,
								data = {
									userEmail = ownerToAdd:email(),
									userID = NotNull(),
								},
							},
							{
								__typename = "TeamMemberAddedActivityLogEntry",
								message = "Add member",
								actor = user:email(),
								resourceType = "TEAM",
								resourceName = teamSlug,
							},
							{
								__typename = "TeamMembershipTypeChangedActivityLogEntry",
								message = "Changed membership type",
								actor = user:email(),
								resourceType = "TEAM",
								resourceName = teamSlug,
							},
							{
								__typename = "TeamMemberAddedActivityLogEntry",
								message = "Add member",
								actor = user:email(),
								resourceType = "TEAM",
								resourceName = teamSlug,
							},
							{
								__typename = "TeamCreatedActivityLogEntry",
								message = "Created team",
								actor = user:email(),
								resourceType = "TEAM",
								resourceName = teamSlug,
							},
						},
					},
				},
			},
		},
	}
end)
