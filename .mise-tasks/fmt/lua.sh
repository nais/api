#!/usr/bin/env bash
#MISE description="Format lua code using luafmt"
#MISE wait_for=["generate:tester_spec"]

set -e

CodeFormat format -w . --ignores-file ".gitignore" -c ./integration_tests/.editorconfig
