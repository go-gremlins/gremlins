#!/usr/bin/env bash
# compare-runners.sh DEFAULT SCHEMATA: compares two Gremlins runs of the same
# tree, one with the default runner and one with --schemata. Each argument is
# a directory holding the run's JSON report (report.json), its log (log.txt)
# and its exit code (exit). Prints both run times and the schemata fallback
# count, and fails if any mutant's status or the exit code differs.
set -euo pipefail

default=$1
schemata=$2

statuses() {
  jq -r '.files[] | .file_name as $f | .mutations[] | "\($f):\(.line):\(.column) \(.type) \(.status)"' "$1/report.json" | sort
}

echo "Default runner:  $(jq -r '.elapsed_time' "$default/report.json")s, exit $(cat "$default/exit")"
echo "--schemata:      $(jq -r '.elapsed_time' "$schemata/report.json")s, exit $(cat "$schemata/exit")"
grep -h '^Schemata: ' "$schemata/log.txt" || echo "--schemata logged no summary"

diffs=$(diff <(statuses "$default") <(statuses "$schemata") || true)
failed=0
if [ -n "$diffs" ]; then
  echo "Statuses differ (< default runner, > --schemata):"
  echo "$diffs"
  failed=1
fi
if [ "$(cat "$default/exit")" != "$(cat "$schemata/exit")" ]; then
  echo "Exit codes differ"
  failed=1
fi
if [ "$failed" = 0 ]; then
  echo "Every one of $(statuses "$default" | wc -l) mutants has the same status under both runners"
fi
exit "$failed"
