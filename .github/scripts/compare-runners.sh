#!/usr/bin/env bash
# compare-runners.sh DEFAULT SCHEMATA: compares two Gremlins runs of the same
# tree, one with the default runner and one with --schemata. Each argument is
# a directory holding the run's JSON report (report.json), its log (log.txt)
# and its exit code (exit). Prints both run times and the schemata fallback
# count, and fails if any mutant's status or the exit code differs, or if
# either run left no report, no exit code or no mutants to compare.
set -euo pipefail

default=$1
schemata=$2

for run in "$default" "$schemata"; do
  for f in report.json exit; do
    if [ ! -s "$run/$f" ]; then
      echo "$run/$f is missing or empty: the run did not finish"
      exit 1
    fi
  done
done

statuses() {
  jq -r '.files[] | .file_name as $f | .mutations[] | "\($f):\(.line):\(.column) \(.type) \(.status)"' "$1/report.json" | sort
}

echo "Default runner:  $(jq -r '.elapsed_time' "$default/report.json")s, exit $(cat "$default/exit")"
echo "--schemata:      $(jq -r '.elapsed_time' "$schemata/report.json")s, exit $(cat "$schemata/exit")"
grep -h '^Schemata: ' "$schemata/log.txt" || echo "--schemata logged no summary"

n=$(statuses "$default" | wc -l)
if [ "$n" -eq 0 ] || [ "$(statuses "$schemata" | wc -l)" -eq 0 ]; then
  echo "A run reported no mutants: nothing to compare"
  exit 1
fi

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
  echo "Every one of $n mutants has the same status under both runners"
fi
exit "$failed"
