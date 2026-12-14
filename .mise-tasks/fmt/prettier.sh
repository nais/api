#!/usr/bin/env sh
#MISE description="Format non-go and non-lua code using prettier"
#MISE wait_for=["generate:*"]

set -e

pnpm exec prettier --write .
