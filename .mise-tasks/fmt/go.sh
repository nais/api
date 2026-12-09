#!/usr/bin/env sh
#MISE description="Format go code using gofumpt"
#MISE wait_for=["generate:*"]

set -e

go tool mvdan.cc/gofumpt -w ./
