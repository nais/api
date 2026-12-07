local member = User.new("backup-member", "backup-member@usersen.com")
local outsider = User.new("backup-outsider", "backup-outsider@usersen.com")
local adminOutsider = User.new("backup-admin-outsider", "backup-admin@usersen.com", "backup-admin-ext")
adminOutsider:admin(true)
local team = Team.new("pg-crud-team", "Postgres backups", "#backups")
team:addMember(member)
local teamSa = ServiceAccount.new("backup-export-sa", "pg-crud-team")
teamSa:assignRole("Team member")
local globalSa = ServiceAccount.new("global-backup-sa")
globalSa:assignRole("Team member")
Helper.readK8sResources("k8s_resources/postgres_crud")
Helper.readK8sResources("k8s_resources/postgres_backups")

Test.gql("A retained backup is visible without its source database", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[{ team(slug: "pg-crud-team") {
		environment(name: "dev") {
			postgresBackup(name: "retained-backup") {
				name sourcePostgres phase majorVersion diskSize extensions sizeBytes completedAt expiresAt
				teamEnvironment { environment { name } }
			}
			expired: postgresBackup(name: "expired-backup") {
				name expiresAt
			}
		}
		postgresBackups(first: 1, filter: { environments: ["dev"], sourcePostgres: "deleted-source" }) {
			nodes { name teamEnvironment { environment { name } } }
			pageInfo { totalCount }
		}
		unsup: postgresBackups(filter: { environments: ["dev-fss"] }) {
			pageInfo { totalCount }
		}
	} }]]
	t.check { data = { team = {
		environment = {
			postgresBackup = {
				name = "retained-backup", sourcePostgres = "deleted-source", phase = "COMPLETED",
				majorVersion = "17", diskSize = "20Gi", extensions = { "vector" },
				sizeBytes = 5368709120, completedAt = "2026-11-25T10:01:00Z", expiresAt = Null,
				teamEnvironment = { environment = { name = "dev" } },
			},
			expired = {
				name = "expired-backup", expiresAt = "2020-01-31T00:01:00Z",
			},
		},
		postgresBackups = {
			nodes = { { name = "retained-backup", teamEnvironment = { environment = { name = "dev" } } } },
			pageInfo = { totalCount = 1 },
		},
		unsup = { pageInfo = { totalCount = 0 } },
	} } }
end)

Test.gql("Only team members can read standalone backups", function(t)
	t.addHeader("x-user-email", outsider:email())
	t.query [[{ team(slug: "pg-crud-team") { environment(name: "dev") { postgresBackup(name: "retained-backup") { name } } } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "team", "environment", "postgresBackup" }, message = Contains('"postgres.backups.read" permission') } } }
end)

Test.gql("Non-members cannot create or delete standalone backups", function(t)
	t.addHeader("x-user-email", outsider:email())
	t.query [[mutation { createPostgresBackup(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "denied-backup", sourcePostgres: "existing"
	}) { backup { name } } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgresBackup" }, message = Contains('"postgres.backups.create" permission') } } }

	t.query [[mutation { deletePostgresBackup(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) { deletionRequested } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "deletePostgresBackup" }, message = Contains('"postgres.backups.delete" permission') } } }
end)

Test.gql("A team member can request a standalone backup", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[mutation { createPostgresBackup(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "fresh-backup", sourcePostgres: "existing", retentionDays: 7
	}) { backup { name sourcePostgres retentionDays phase } } }]]
	t.check { data = { createPostgresBackup = { backup = {
		name = "fresh-backup", sourcePostgres = "existing", retentionDays = 7, phase = "PREPARING",
	} } } }
end)

Test.k8s("Creating a standalone backup writes a separate resource", function(t)
	t.check("nais.io/v1", "postgresbackups", "dev", team:slug(), "fresh-backup", {
		apiVersion = "nais.io/v1",
		kind = "PostgresBackup",
		metadata = Ignore(),
		spec = { postgres = "existing", retentionDays = 7 },
	})
end)

Test.gql("A team member can restore a new Postgres from a completed standalone backup after the source is gone",
	function(t)
		t.addHeader("x-user-email", member:email())
		t.query [[mutation { createPostgres(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "restored-from-backup", majorVersion: "17",
		backupName: "retained-backup"
	}) { postgres {
		name majorVersion extensions resources { diskSize }
		recovery { sourcePostgres backupName targetTime completed failureMessage }
	} } }]]
		t.check { data = { createPostgres = { postgres = {
			name = "restored-from-backup", majorVersion = "17", extensions = { "vector" },
			resources = { diskSize = "20Gi" },
			recovery = {
				sourcePostgres = "deleted-source", backupName = "retained-backup",
				targetTime = Null, completed = false, failureMessage = Null,
			},
		} } } }
	end)

Test.k8s("Restoring from a standalone backup creates a clean Postgres and companion PostgresRecovery", function(t)
	t.check("nais.io/v1", "postgres", "dev", team:slug(), "restored-from-backup", {
		apiVersion = "nais.io/v1",
		kind = "Postgres",
		metadata = Ignore(),
		spec = {
			majorVersion = "17",
			extensions = { { name = "vector" } },
			resources = { diskSize = "20Gi" },
		},
	})
	t.check("nais.io/v1", "postgresrecoveries", "dev", team:slug(), "restored-from-backup", {
		apiVersion = "nais.io/v1",
		kind = "PostgresRecovery",
		metadata = Ignore(),
		spec = {
			postgres = "restored-from-backup",
			backup = {
				sourcePostgres = "deleted-source",
				backupName = "retained-backup",
				backupUID = "retained-backup-uid",
				bucketName = "private-bucket",
				prefix = "retained-backup",
				serverName = "pg-deleted-source-main",
				backupID = "20261125T100000",
			},
		},
	})
end)

Test.gql("Companion recovery is resolved on team listing and update mutations", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[{ team(slug: "pg-crud-team") {
		postgreses(filter: { environments: ["dev"] }) {
			nodes { name recovery { sourcePostgres backupName targetTime completed failureMessage } }
		}
	} }]]
	t.check { data = { team = { postgreses = { nodes = {
		{ name = "awaiting-cluster", recovery = Null },
		{ name = "existing",         recovery = Null },
		{
			name = "restored-from-backup",
			recovery = {
				sourcePostgres = "deleted-source", backupName = "retained-backup",
				targetTime = Null, completed = false, failureMessage = Null,
			},
		},
	} } } } }

	t.query [[mutation { updatePostgres(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "restored-from-backup",
		backupRetentionDays: 7
	}) { postgres {
		name backupRetentionDays
		recovery { sourcePostgres backupName targetTime completed failureMessage }
	} } }]]
	t.check { data = { updatePostgres = { postgres = {
		name = "restored-from-backup", backupRetentionDays = 7,
		recovery = {
			sourcePostgres = "deleted-source", backupName = "retained-backup",
			targetTime = Null, completed = false, failureMessage = Null,
		},
	} } } }
end)

Test.gql("Restoring from a standalone backup is rejected when not completed, expired, or disk is smaller", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[mutation { createPostgres(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "restore-incomplete", majorVersion: "17",
		backupName: "fresh-backup"
	}) { postgres { name } } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgres" }, message = Contains("not completed") } } }

	t.query [[mutation { createPostgres(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "restore-expired", majorVersion: "17",
		backupName: "expired-backup"
	}) { postgres { name } } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgres" }, message = Contains("has expired") } } }

	t.query [[mutation { createPostgres(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "restore-small-disk", majorVersion: "17",
		backupName: "retained-backup", diskSize: "10Gi"
	}) { postgres { name } } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgres" }, message = Contains("must not be smaller than the backup") } } }
end)

Test.gql("Non-members cannot generate signed download URLs for a completed backup", function(t)
	t.addHeader("x-user-email", outsider:email())
	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) { expiresAt } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgresBackupDownload" }, message = Contains('"postgres.backups.download" permission') } } }
end)

Test.gql("Global admins who are not team members cannot generate signed download URLs", function(t)
	t.addHeader("x-user-email", adminOutsider:email())
	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) { expiresAt } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgresBackupDownload" }, message = Contains('"postgres.backups.download" permission') } } }
end)

Test.gql("Global service accounts cannot generate signed download URLs", function(t)
	t.addHeader("Authorization", "Bearer " .. globalSa:token())
	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) { expiresAt } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgresBackupDownload" }, message = Contains('"postgres.backups.download" permission') } } }
end)

Test.gql("Team-scoped service accounts can generate signed download URLs", function(t)
	t.addHeader("Authorization", "Bearer " .. teamSa:token())
	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) { backup { name } files { key } } }]]
	t.check { data = { createPostgresBackupDownload = {
		backup = { name = "retained-backup" },
		files = {
			{ key = "server/base/20261125T100000/backup.info" },
			{ key = "server/base/20261125T100000/data.tar.gz" },
			{ key = "server/wals/0000000100000000/000000010000000000000001.gz" },
			{ key = "nais-backup.json" },
		},
	} } }
end)

Test.gql("Signed download URLs require a completed, non-expired backup and return verified archive files", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "fresh-backup"
	}) { expiresAt } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgresBackupDownload" }, message = Contains("not completed") } } }

	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "expired-backup"
	}) { expiresAt } }]]
	t.check { data = Null, errors = { { locations = NotNull(), path = { "createPostgresBackupDownload" }, message = Contains("has expired") } } }

	t.query [[mutation { createPostgresBackupDownload(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) {
		backup { name phase }
		expiresAt
		files { key url sizeBytes sha256 }
	} }]]
	t.check { data = { createPostgresBackupDownload = {
		backup = { name = "retained-backup", phase = "COMPLETED" },
		expiresAt = NotNull(),
		files = {
			{
				key = "server/base/20261125T100000/backup.info",
				url = Contains("https://storage.googleapis.com/private-bucket/retained-backup/server/base/20261125T100000/backup.info?"),
				sizeBytes = 1024,
				sha256 = string.rep("a", 64),
			},
			{
				key = "server/base/20261125T100000/data.tar.gz",
				url = Contains("https://storage.googleapis.com/private-bucket/retained-backup/server/base/20261125T100000/data.tar.gz?"),
				sizeBytes = 5368700000,
				sha256 = string.rep("b", 64),
			},
			{
				key = "server/wals/0000000100000000/000000010000000000000001.gz",
				url = Contains("https://storage.googleapis.com/private-bucket/retained-backup/server/wals/0000000100000000/000000010000000000000001.gz?"),
				sizeBytes = 8096,
				sha256 = string.rep("c", 64),
			},
			{
				key = "nais-backup.json",
				url = Contains("https://storage.googleapis.com/private-bucket/retained-backup/nais-backup.json?"),
				sizeBytes = NotNull(),
				sha256 = NotNull(),
			},
		},
	} } }
end)

Test.gql("Backup deletion does not require the source database", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[mutation { deletePostgresBackup(input: {
		teamSlug: "pg-crud-team", environmentName: "dev", name: "retained-backup"
	}) { deletionRequested } }]]
	t.check { data = { deletePostgresBackup = { deletionRequested = true } } }
end)

Test.gql("Standalone backup requests are audited", function(t)
	t.addHeader("x-user-email", member:email())
	t.query [[{ team(slug: "pg-crud-team") { activityLog(filter: {
		activityTypes: [POSTGRES_BACKUP_CREATED, POSTGRES_BACKUP_DOWNLOAD_CREATED, POSTGRES_BACKUP_DELETION_REQUESTED]
	}) { pageInfo { totalCount } } } }]]
	t.check { data = { team = { activityLog = { pageInfo = { totalCount = 4 } } } } }
end)
