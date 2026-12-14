#!/usr/bin/env sh
#MISE description="Generate Tester lua spec"
#MISE wait_for=["generate:mocks"]
#MISE depends_post=["fmt:lua"]

set -e

go run --tags integration_test ./cmd/tester_spec
