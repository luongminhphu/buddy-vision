#!/usr/bin/env bash
# Prints what ci.yml has to do, as chips=[…], rust=true|false and package=true|false. Only main and tags put out a version, so
# they do everything. A branch is tested on one kind of chip, and builds the rest only when it changed something that goes in.
set -euo pipefail
all='[{"arch":"amd64","runner":"ubuntu-latest"},{"arch":"arm64","runner":"ubuntu-24.04-arm"}]'
one='[{"arch":"arm64","runner":"ubuntu-24.04-arm"}]' # the one of most home servers

if [[ $GITHUB_REF != refs/heads/* || $GITHUB_REF == refs/heads/main ]]; then
  printf '%s\n' "chips=$all" rust=true package=true
  exit
fi
changed=$(git diff --name-only --no-renames origin/main...HEAD -- server deploy .github/workflows/ci.yml .github/ci-parts.sh .github/card-starts.sh .github/look.sh)
has() { grep -qE "$1" <<< "$changed" && echo true || echo false; }
# Whatever is not named here counts as part of the image, so a new folder that the Dockerfile lacks is found on the branch.
rest=$(grep -vE '^server/([^/]+\.(go|test\.mjs)|en\.json|makers\.txt|web/.*|releases/.*)$|_test\.go$|\.md$' <<< "$changed" || true)
printf '%s\n' "chips=$one" "rust=$(has '^server/(camera|face|zigbee)/|^\.github/')" "package=$([ -n "$rest" ] && echo true || echo false)"
echo "::notice::Changed in the image: $(paste -sd" " - <<< "${rest:-nothing}" | cut -c1-300)" >&2
