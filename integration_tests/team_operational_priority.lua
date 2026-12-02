local user = User.new()
Team.new("high-a", "purpose", "#channel")

Test.gql("Existing cost ordering works without v0s", function(t)
	t.addHeader("x-user-email", user:email())
	t.query([[
		{
			cost: teams(orderBy: {field: ACCUMULATED_COST, direction: DESC},
				filter: {teamScope: {teamSlugs: ["high-a"]}}) { nodes { slug } }
		}
	]])
	t.check { data = {
		cost = { nodes = { { slug = "high-a" } } },
	} }
end)
