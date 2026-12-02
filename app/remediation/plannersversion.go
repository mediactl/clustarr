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

// plannersVersion is computed once: the list is fixed at build.
var plannersVersion = func() string {
	lines := make([]string, 0, len(plannerVersions))
	for _, name := range slices.Sorted(maps.Keys(plannerVersions)) {
		lines = append(lines, fmt.Sprintf("%s=%d", name, plannerVersions[name]))
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}()

// PlannersVersion names the set of code versions a pass ran: the hex
// SHA-256 of the sorted name=version lines. A progress row with another is
// the pacer's version lane's (C3).
func PlannersVersion() string { return plannersVersion }
