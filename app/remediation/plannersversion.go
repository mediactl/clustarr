/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package remediation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// plannerVersions names, one version each, the code the loop passes a key
// with (the ADR-0025 batch, C1; R§3.4's planners_version): the MediaFile
// planners ("planner/<name>") and actuators ("actuator/<name>"), the item
// stages ("stage/<name>") and each item kind's own pass ("item/<kind>").
// RAISE an entry's version with any change to what that code writes for the
// same inputs: every key passed under the old set is then passed again by
// the pacer's version lane, at its bounded rate. TestEveryPlannerHasAVersion
// (app/remediation/manager) holds the list to what production registers.
var plannerVersions = map[string]int{
	"planner/" + string(PlannerProbe):     1,
	"planner/" + string(PlannerTranscode): 1,
	"planner/" + string(PlannerGraft):     1,
	"planner/" + string(PlannerNaming):    1,
	"planner/" + string(PlannerSubtitles): 1,
	"planner/" + string(PlannerMarkers):   1,
	"actuator/replay":                     1,
	"actuator/rename":                     1,
	"stage/" + string(StageGrab):          1,
	"stage/" + string(StageDownloads):     1,
	"stage/" + string(StageSearch):        1,
	"stage/" + string(StageMetadata):      1,
	"stage/" + string(StageImageSet):      1,
	"stage/" + string(StageArtwork):       1,
	"stage/" + string(StageOverlay):       1,
	"stage/" + string(StageNFO):           1,
	"stage/" + string(StageTrailers):      1,
	"item/" + string(KindMovie):           1,
	"item/" + string(KindSeries):          1,
	"item/" + string(KindEpisode):         1,
	"item/" + string(KindArtist):          1,
	"item/" + string(KindAlbum):           1,
	"item/" + string(KindAuthor):          1,
	"item/" + string(KindBook):            1,
	"item/" + string(KindAudiobook):       1,
	"item/" + string(KindComic):           1,
	"item/" + string(KindIssue):           1,
}

// PlannerVersions is a copy of the loop's code versions, by name.
func PlannerVersions() map[string]int { return maps.Clone(plannerVersions) }

// versionOf hashes the sorted name=version lines of the entries keep picks.
func versionOf(versions map[string]int, keep func(name string) bool) string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(versions)) {
		if keep(name) {
			lines = append(lines, fmt.Sprintf("%s=%d", name, versions[name]))
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// kindVersions is each key kind's version, computed once: the list is
// fixed at build.
var kindVersions = kindVersionsOf(plannerVersions)

// kindVersionsOf is each key kind's version under versions: a MediaFile's
// from the planners and actuators, an item kind's from its own pass and
// the stages.
func kindVersionsOf(versions map[string]int) map[KeyKind]string {
	out := map[KeyKind]string{
		KindMediaFile: versionOf(versions, func(n string) bool {
			return strings.HasPrefix(n, "planner/") || strings.HasPrefix(n, "actuator/")
		}),
	}
	for name := range versions {
		if kind, ok := strings.CutPrefix(name, "item/"); ok {
			out[KeyKind(kind)] = versionOf(versions, func(n string) bool { return n == name || strings.HasPrefix(n, "stage/") })
		}
	}
	return out
}

// PlannersVersionOf names the code a pass of a kind's key runs (the
// architect, 2026-12-01: one version per kind, so a change re-passes only
// the kinds it touches): for a MediaFile the planners and actuators, for an
// item kind its own pass and the item stages. The hex SHA-256 of the sorted
// name=version lines; a progress row with another is the pacer's version
// lane's (C3).
func PlannersVersionOf(kind KeyKind) string { return kindVersions[kind] }

// PlannersVersions is every kind's current version, for the version lane.
func PlannersVersions() map[KeyKind]string { return maps.Clone(kindVersions) }
