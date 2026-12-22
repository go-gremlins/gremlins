#!/usr/bin/env bash
# compare-runners.sh DEFAULT SCHEMATA: compares two Gremlins runs of the same
# tree, one with the per-mutant runner and one with --schemata. Each argument
# is a directory holding the run's JSON report (report.json), its log
# (log.txt) and its exit code (exit). Prints both run times, the schemata
# fallback count and every mutant whose status differs. Fails if a status
# differs other than as reach recording explains (LIVED to NOT COVERED, or
# KILLED to ERRORED, with the reason not_reached), if the exit codes differ
# with no such mutant, or if either run left no report, no exit code or no
# mutants to compare.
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

count() {
  jq '[.files[]?.mutations[]?] | length' "$1/report.json"
}

# One line per mutant whose status differs: "explained" or "differs", a tab,
# and the mutant with both statuses.
differences() {
  jq -rn --slurpfile default "$default/report.json" --slurpfile schemata "$schemata/report.json" '
    def mutants: [.[0].files[] | .file_name as $f | .mutations[]
      | {key: "\($f):\(.line):\(.column) \(.type)", value: {status, reason}}] | from_entries;
    ($default | mutants) as $d | ($schemata | mutants) as $s
    | ($d + $s | keys[]) as $k
    | ($d[$k].status // "absent") as $from | ($s[$k].status // "absent") as $to
    | select($from != $to)
    | (if $s[$k].reason == "not_reached"
        and ([$from, $to] == ["LIVED", "NOT COVERED"] or [$from, $to] == ["KILLED", "ERRORED"])
      then "explained" else "differs" end) + "\t\($k): \($from) -> \($to)"'
}

echo "Per-mutant runner: $(jq -r '.elapsed_time' "$default/report.json")s, exit $(cat "$default/exit")"
echo "--schemata:        $(jq -r '.elapsed_time' "$schemata/report.json")s, exit $(cat "$schemata/exit")"
grep -h '^Schemata: ' "$schemata/log.txt" || echo "--schemata logged no summary"

n=$(count "$default")
m=$(count "$schemata")
if [ "$n" -eq 0 ] || [ "$m" -eq 0 ]; then
  echo "A run reported no mutants: nothing to compare"
  exit 1
fi

failed=0
if [ "$n" != "$m" ]; then
  echo "The runs report $n and $m mutants"
  failed=1
fi
diffs=$(differences)
explained=$(sed -n $'s/^explained\t//p' <<< "$diffs")
unexplained=$(sed -n $'s/^differs\t//p' <<< "$diffs")
if [ -n "$explained" ]; then
  echo "The mutant's code never ran with --schemata (per-mutant runner -> --schemata):"
  echo "$explained"
fi
if [ -n "$unexplained" ]; then
  echo "Statuses differ (per-mutant runner -> --schemata):"
  echo "$unexplained"
  failed=1
fi
if [ "$(cat "$default/exit")" != "$(cat "$schemata/exit")" ]; then
  echo "Exit codes differ"
  # A mutant that was never reached counts differently toward the thresholds
  # and --fail-on.
  if [ -z "$explained" ]; then
    failed=1
  fi
fi
if [ "$failed" = 0 ]; then
  echo "All $n mutants have the same status under both runners, or a difference reach recording explains"
fi
exit "$failed"
