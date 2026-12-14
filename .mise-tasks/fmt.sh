#!/usr/bin/env sh
#MISE description="Format all code"
# Keep formatters in the same post-task phase as the generators so that
# `mise run fmt ::: generate` runs each formatter only once.
#MISE depends_post=["fmt:*"]
