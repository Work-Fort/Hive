#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Prints the failing parts of a CI log as one GitHub error annotation.
set -euo pipefail

log=$1
text=$(grep -E -B 15 -A 3 -- '--- FAIL|DATA RACE|panic:|FAIL[[:space:]]+github.com|\[(lint|build[^]]*)\] .*(\.go:[0-9]+|[Ee]rror)' "$log" || tail -n 60 "$log")
text=$(printf '%s' "$text" | grep -vE -- '=== (RUN|PAUSE|CONT)|--- PASS|\.sql \(' | tail -c 12000 || true)
text=${text:-$(tail -n 60 "$log")}
text=${text//'%'/%25}
text=${text//$'\r'/%0D}
text=${text//$'\n'/%0A}
printf '::error title=CI failure::%s\n' "$text"
