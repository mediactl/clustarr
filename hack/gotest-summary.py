#!/usr/bin/env python3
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

# gotest-summary.py reads `go test -json` on stdin and prints one line a
# package -- its verdict, how many top-level tests ran and how many skipped
# -- with every failed test's output, and exits 1 when anything failed. A
# package whose every test skipped (an envtest-only package without
# KUBEBUILDER_ASSETS) reads "ok, 0 run" and is marked, so a skip never
# passes for proof (make test-pkgs; the ADR-0025 batch, the architect on
# C7).
import collections
import json
import sys

ran = collections.Counter()
skipped = collections.Counter()
verdict = {}
outputs = collections.defaultdict(list)
failed_tests = collections.defaultdict(list)
order = []

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        ev = json.loads(line)
    except ValueError:
        # Not an event (a build error printed raw): show it.
        print(line)
        continue
    pkg = ev.get("Package") or ev.get("ImportPath", "")
    action = ev.get("Action")
    test = ev.get("Test")
    if pkg and pkg not in verdict:
        verdict[pkg] = None
        order.append(pkg)
    if action in ("output", "build-output"):
        outputs[(pkg, test)].append(ev.get("Output", ""))
        continue
    if test is None:
        if action in ("pass", "fail", "skip", "build-fail"):
            verdict[pkg] = "FAIL" if action in ("fail", "build-fail") else action
        continue
    if "/" in test:
        if action == "fail":
            failed_tests[pkg].append(test)
        continue
    if action == "pass":
        ran[pkg] += 1
    elif action == "fail":
        ran[pkg] += 1
        failed_tests[pkg].append(test)
    elif action == "skip":
        skipped[pkg] += 1

# No package's verdict at all is a go test that never ran (a pattern that
# matched nothing, a toolchain error): never an ok.
bad = not any(v is not None for v in verdict.values())
if bad:
    print("no package reported a verdict: go test did not run")
for pkg in order:
    v = verdict.get(pkg)
    if v is None:
        continue
    if v == "skip":
        print(f"?    {pkg}  (no test files)")
        continue
    mark = ""
    if v == "pass" and ran[pkg] == 0 and skipped[pkg] > 0:
        mark = "  <- nothing ran"
    print(f"{'ok ' if v == 'pass' else 'FAIL'} {pkg}  ({ran[pkg]} run, {skipped[pkg]} skipped){mark}")
    if v == "FAIL":
        bad = True
        shown = False
        for test in failed_tests[pkg]:
            if "/" in test:
                continue  # printed with its top-level test
            # The test's own output and its subtests', in the order run.
            out = "".join(o for (p, t), lines in outputs.items() if p == pkg and t is not None
                          and (t == test or t.startswith(test + "/")) for o in lines)
            if out:
                sys.stdout.write(out)
                shown = True
        if not shown:
            sys.stdout.write("".join(outputs[(pkg, None)]))
sys.exit(1 if bad else 0)
