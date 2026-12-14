#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Fails when any commit in the given range carries a Conventional Commits
# breaking-change marker ("type(scope)!:" subject or a "BREAKING CHANGE" /
# "BREAKING-CHANGE" footer). Such commits make github-tag-action cut a major
# release, which requires Kaz's explicit authorization (#pylon#44, #pylon#47).
#
# Authorize an intended major bump by setting the repository variable
# ALLOW_MAJOR_BUMP=true (repo admins only) for that release, then unset it.
#
# Usage: check-breaking-changes.sh <rev-range>
#   e.g. check-breaking-changes.sh origin/master..HEAD
#        check-breaking-changes.sh "$(git describe --tags --abbrev=0 --match 'v*')..HEAD"
set -euo pipefail

range="${1:?usage: $0 <rev-range>}"

if [ "${ALLOW_MAJOR_BUMP:-}" = "true" ]; then
  echo "ALLOW_MAJOR_BUMP=true: breaking-change check skipped (authorized major bump)."
  exit 0
fi

commits=$(git rev-list --no-merges "$range")  # fails loudly on a bad range

bad=0
while IFS= read -r sha; do
  [ -n "$sha" ] || continue
  subject=$(git log -1 --format=%s "$sha")
  body=$(git log -1 --format=%b "$sha")
  if printf '%s\n' "$subject" | grep -Eq '^[A-Za-z]+(\([^)]*\))?!:' ||
     printf '%s\n' "$body" | grep -Eq '^[[:space:]*]*BREAKING[ -]CHANGE([:[:space:]]|$)'; then
    echo "::error::Unauthorized breaking-change commit ${sha:0:12}: ${subject}"
    bad=1
  fi
done <<< "$commits"

if [ "$bad" -ne 0 ]; then
  cat <<'MSG'
Breaking-change markers (`!:` / BREAKING CHANGE) trigger a major version bump.
They require Kaz's explicit authorization. Reword the commit(s), or have a repo
admin set the ALLOW_MAJOR_BUMP=true repository variable for an approved major release.
MSG
  exit 1
fi
echo "No breaking-change commits in ${range}."
