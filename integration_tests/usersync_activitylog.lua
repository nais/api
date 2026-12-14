local viewer = User.new()
local admin = User.new()
admin:admin(true)
Team.new("sync-test", "purpose", "#channel")

Helper.SQLExec(
	[[
	INSERT INTO activity_log_entries (actor, action, resource_type, resource_name, data)
	VALUES ('user-sync', 'UPDATE_USER', 'USER_SYNC', 'updated@example.com', convert_to(jsonb_build_object(
		'userID', $1::uuid, 'userName', 'Updated Name', 'userEmail', 'updated@example.com',
		'oldUserName', 'Previous Name', 'oldUserEmail', 'previous@example.com'
	)::text, 'UTF8'))
]],
	viewer:id()
)

Test.gql("User sync events are visible to non-admins in the tenant activity log", function(t)
	t.addHeader("x-user-email", viewer:email())

	t.query [[
		{
			activityLog(filter: {resourceTypes: [USER_SYNC], activityTypes: [USER_SYNC_USER_UPDATED]}) {
				nodes {
					id
					actor
					resourceName
					teamSlug
					environmentName
					... on UserSyncUserUpdatedActivityLogEntry {
						activityType
						data {
							__typename
							userID externalID userName userEmail oldUserName oldUserEmail
						}
					}
				}
				facets { activityTypes { activityType count } }
			}
			scoped: activityLog(filter: {resourceTypes: [USER_SYNC], teamScope: {teamSlugs: ["sync-test"]}}) {
				pageInfo { totalCount }
			}
		}
	]]

	t.check {
		data = {
			activityLog = {
				nodes = {
					{
						id = NotNull(),
						actor = "user-sync",
						resourceName = "updated@example.com",
						teamSlug = Null,
						environmentName = Null,
						activityType = "USER_SYNC_USER_UPDATED",
						data = {
							__typename = "UserSyncUserUpdatedActivityLogEntryData",
							userID = NotNull(),
							externalID = Null,
							userName = "Updated Name",
							userEmail = "updated@example.com",
							oldUserName = "Previous Name",
							oldUserEmail = "previous@example.com",
						},
					},
				},
				facets = { activityTypes = { { activityType = "USER_SYNC_USER_UPDATED", count = 1 } } },
			},
			scoped = { pageInfo = { totalCount = 0 } },
		},
	}
end)

Test.gql("The deprecated query reads from the same log", function(t)
	t.addHeader("x-user-email", admin:email())
	t.query [[
		{
			userSyncLog {
				nodes {
					userName
					... on UserUpdatedUserSyncLogEntry { oldUserEmail }
				}
			}
		}
	]]
	t.check {
		data = { userSyncLog = { nodes = { { userName = "Updated Name", oldUserEmail = "previous@example.com" } } } },
	}
end)
