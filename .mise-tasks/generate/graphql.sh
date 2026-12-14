#!/usr/bin/env sh
#MISE description="Generate graphql code using gqlgen"
#MISE depends_post=["fmt:go"]

set -e

go tool github.com/99designs/gqlgen generate --config .configs/gqlgen.yaml
go run ./cmd/gen_complexity
