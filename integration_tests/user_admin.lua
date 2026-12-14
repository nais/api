local admin = User.new("Admin", "admin@example.com", "admin")
admin:admin(true)
local target = User.new("Target", "target@example.com", "target", "TENANT")

Test.gql("A user cannot grant themselves admin access", function(t)
	t.addHeader("x-user-email", target:email())
	t.query(string.format([[
		mutation { grantUserAdmin(input: { userEmail: "%s" }) { user { isAdmin } } }
	]], target:email()))
	t.check {
		data = Null,
		errors = { {
			message = "You are authenticated, but your account is not authorized to perform this action.",
			path = { "grantUserAdmin" },
			locations = NotNull(),
		} },
	}
end)

Test.gql("A global admin cannot manage the group when user sync is disabled", function(t)
	t.addHeader("x-user-email", admin:email())
	t.query(string.format([[
		mutation { revokeUserAdmin(input: { userEmail: "%s" }) { user { isAdmin } } }
	]], target:email()))
	t.check {
		data = Null,
		errors = { {
			message = "User sync is disabled, so the Google admin group cannot be managed through the API.",
			path = { "revokeUserAdmin" },
			locations = NotNull(),
		} },
	}
end)
