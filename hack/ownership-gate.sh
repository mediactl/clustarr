#!/usr/bin/env bash
# Copyright 2026 The Clustarr Authors.
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU General Public License as published by
# the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU General Public License for more details.
#
# You should have received a copy of the GNU General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.

# ownership-gate.sh FILE fails when the strict ownership observer wrote any
# finding during a test run (pkg/library/ownership/observe): a write outside
# its writer's share in the ownership table, which server-side apply takes
# silently. Each line of FILE is one finding (kind, manager, paths,
# namespace); this prints them grouped and exits 1, so a new finding fails
# the run that made it (the architect, ADR-0025 batch, before phase D).
set -euo pipefail
file="${1:?usage: ownership-gate.sh FINDINGS_FILE}"
if [[ ! -s "${file}" ]]; then
  exit 0
fi
echo "ownership gate: $(wc -l < "${file}") finding(s): a test wrote outside its writer's share in pkg/library/ownership's table" >&2
python3 - "${file}" >&2 <<'PY'
import collections, json, sys
counts = collections.Counter()
namespaces = collections.defaultdict(set)
for line in open(sys.argv[1]):
    line = line.strip()
    if not line:
        continue
    f = json.loads(line)
    key = (f.get("what"), f.get("kind"), f.get("manager") or "(none)", f.get("subresource"),
           ", ".join(sorted(set(f.get("paths") or []))))
    counts[key] += 1
    namespaces[key].add(f.get("namespace", ""))
for key, n in counts.most_common():
    print(f"  {n:4d} {' | '.join(key)}  (namespaces: {', '.join(sorted(namespaces[key]))[:120]})")
PY
echo "write each as the share that owns the field (pkg/library/ownership/kinds.go), or amend the table with its reason" >&2
exit 1
