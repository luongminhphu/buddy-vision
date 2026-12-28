#!/usr/bin/env bash
# Prints which iPhone tests each Mac runs, as parts=[{"name": …, "only": …}, …]. An empty list means that nothing is left to test.
set -euo pipefail
file=ios/BuddyVisionUITests/DemoTests.swift
note() { echo "::notice::$1" >&2; }
only() { sed 's#^#-only-testing:BuddyVisionUITests/DemoTests/#' | paste -sd' ' -; }

if [ "$GITHUB_REF" = refs/heads/main ]; then
  files() { git rev-parse "$1:ios" "$1:.github/workflows/ios.yml" "$1:.github/ios-tests.sh" 2>/dev/null; }
  while read -r id sha; do
    [ "$(files "$sha")" = "$(files HEAD)" ] || continue
    # A run with only some of the tests has no "1 of 3".
    gh api "repos/$GITHUB_REPOSITORY/actions/runs/$id/jobs" --jq '.jobs[].name' | grep -qF '(1 of 3)' || continue
    note "All tests already passed with these files in run $id"
    echo 'parts=[]'
    exit
  done < <(gh api "repos/$GITHUB_REPOSITORY/actions/workflows/ios.yml/runs?status=success&event=push&per_page=30" --jq '.workflow_runs[] | "\(.id) \(.head_sha)"')
else
  tests=$(printf '%s\n' "$MESSAGE" | sed -n 's/^Tests: *//p' | tail -1 | tr -d '\r')
  changed=$(git diff --name-only origin/main...HEAD -- ios .github/workflows/ios.yml .github/ios-tests.sh)
  if [ -z "$tests" ] && [ -n "$changed" ] && ! printf '%s\n' "$changed" | grep -qvE '\.xcassets/|\.xcstrings$|/Guide\.swift$|/pictures\.mjs$'; then
    tests="testEveryScreen testEnglish"
  fi
  if [ -n "$tests" ]; then
    read -ra tests <<< "$tests"
    for test in "${tests[@]}"; do
      [[ $test =~ ^test[A-Za-z0-9]+$ ]] && grep -q "func $test()" "$file" || { echo "::error::There is no test called $test" >&2; exit 1; }
    done
    note "Runs ${tests[*]}"
    jq -nc --arg only "$(printf '%s\n' "${tests[@]}" | only)" '[{name: "chosen", only: $only}]' | sed 's/^/parts=/'
    exit
  fi
fi

# A test with more lines takes longer, which is close enough to give the three Macs as much to do each.
awk 'match($0, /func test[A-Za-z0-9]+/) { test = substr($0, RSTART + 5, RLENGTH - 5) } test { lines[test]++ } END { for (test in lines) print lines[test], test }' "$file" |
  sort -k1,1rn -k2 |
  awk '{ part = 1; for (i = 2; i <= 3; i++) if (sum[i] + 0 < sum[part] + 0) part = i; sum[part] += $1 + 8; print part, $2 }' |
  jq -Rnc '[inputs | split(" ")] | group_by(.[0]) | map({name: "\(.[0][0]) of 3", only: map("-only-testing:BuddyVisionUITests/DemoTests/" + .[1]) | join(" ")})' | sed 's/^/parts=/'
note "Runs every test"
