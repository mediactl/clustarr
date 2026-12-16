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

package views

import (
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// plexStatus is where a PlexServer or PlexLibrary stands, as a row says it:
// Key for tests, the tile's colour and glyph, a title and a sentence.
type plexStatus struct {
	Key, Tile, Glyph, Title, Detail string
}

// plexCondition is the condition of a type; nil for none.
func plexCondition(conds []*pb.Condition, kind string) *pb.Condition {
	for _, c := range conds {
		if c.GetType() == kind {
			return c
		}
	}
	return nil
}

// plexServerStatus is the PlexServer's Applied condition in words: applied
// (and from what), paused with a plan, or why cluster-plex did not take it.
func plexServerStatus(srv *pb.PlexServer) plexStatus {
	st := srv.GetState()
	applied := plexCondition(st.GetConditions(), "Applied")
	switch {
	case applied == nil || applied.GetObservedGeneration() != srv.GetGeneration():
		return plexStatus{Key: "pending", Tile: "gray", Glyph: "clock", Title: "Waiting for the manager", Detail: "The declaration has not been sent to cluster-plex yet."}
	case applied.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE:
		detail := "cluster-plex applies this declaration"
		if st.GetLeader() != "" {
			detail += ", answered by " + st.GetLeader()
		}
		if at := st.GetLastAppliedAt(); at != nil {
			detail += ", last at " + at.AsTime().UTC().Format("2 Jan 15:04 MST")
		}
		return plexStatus{Key: "applied", Tile: "green", Glyph: "circle-check", Title: "Applied", Detail: detail + "."}
	case applied.GetReason() == "Paused":
		return plexStatus{Key: "paused", Tile: "orange", Glyph: "pause", Title: "Paused", Detail: "Nothing is applied while paused; the plan below is what would be."}
	default:
		return plexStatus{Key: "failed", Tile: "red", Glyph: "circle-x", Title: plexReason(applied.GetReason()), Detail: joinSentences("", applied.GetMessage())}
	}
}

// plexLibraryStatus is a PlexLibrary's Applied condition, with its section
// and folders in Plex once it has them.
func plexLibraryStatus(l *pb.PlexLibrary) plexStatus {
	st := l.GetState()
	applied := plexCondition(st.GetConditions(), "Applied")
	where := ""
	if st.GetSectionKey() != "" {
		where = "Section " + st.GetSectionKey()
		if locs := st.GetLocations(); len(locs) > 0 {
			where += ": " + strings.Join(locs, ", ")
		}
	}
	switch {
	case applied == nil || applied.GetObservedGeneration() != l.GetGeneration():
		return plexStatus{Key: "pending", Tile: "gray", Detail: "Waiting for the manager."}
	case applied.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE:
		if drift := plexCondition(st.GetConditions(), "Drifted"); drift.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE {
			return plexStatus{Key: "drifted", Tile: "orange", Detail: joinSentences(where, drift.GetMessage())}
		}
		return plexStatus{Key: "applied", Tile: "green", Detail: joinSentences(where, "")}
	case applied.GetReason() == "Paused":
		return plexStatus{Key: "paused", Tile: "orange", Detail: joinSentences(where, "Paused with the PlexServer.")}
	default:
		return plexStatus{Key: "failed", Tile: "red", Detail: joinSentences(where, applied.GetMessage())}
	}
}

// joinSentences is where a library is, then a sentence about it: the
// manager's messages are lower-case clauses, made a sentence here.
func joinSentences(where, more string) string {
	if more != "" {
		more = strings.ToUpper(more[:1]) + more[1:]
	}
	switch {
	case where == "":
		return more
	case more == "":
		return where
	}
	return where + ". " + more
}

// plexReason is a condition's reason as a title: words, not CamelCase.
func plexReason(reason string) string {
	switch reason {
	case "Rejected":
		return "Refused by cluster-plex"
	case "Unavailable":
		return "cluster-plex is not answering"
	case "":
		return "Not applied"
	}
	return reason
}

// plexLibrarySummary is what a library is: its type, its agent, whether
// clustarr projects it, and its former titles.
func plexLibrarySummary(l *pb.PlexLibrary) string {
	parts := []string{plexLibraryType(l.GetType()), plexAgent(l.GetAgent())}
	if l.GetMode() == "Native" {
		parts = append(parts, "scanned by Plex")
	} else {
		parts = append(parts, "projected from clustarr")
	}
	if len(l.GetFormerTitles()) > 0 {
		parts = append(parts, "formerly "+strings.Join(l.GetFormerTitles(), ", "))
	}
	return strings.Join(parts, " · ")
}

func plexLibraryType(t string) string {
	switch t {
	case "Movie":
		return "Movies"
	case "Show":
		return "TV shows"
	case "Music":
		return "Music"
	}
	return t
}

func plexLibraryGlyph(t string) string {
	switch t {
	case "Movie":
		return "film"
	case "Show":
		return "tv"
	}
	return "music"
}

// plexAgent is an agent's name as Plex Web shows it.
func plexAgent(a string) string {
	switch a {
	case "Clustarr":
		return "clustarr's agent"
	case "PlexMovie":
		return "Plex Movie"
	case "PlexTVSeries":
		return "Plex TV Series"
	case "PlexMusic":
		return "Plex Music"
	case "PlexMusicNFO":
		return "Personal Media Artists (NFO)"
	}
	return a
}

// plexProviderDetail is a provider's address, and why Plex refused it.
func plexProviderDetail(pr *pb.PlexProviderState) string {
	if pr.GetState() == "Refused" && pr.GetMessage() != "" {
		return pr.GetUri() + ". Refused: " + pr.GetMessage()
	}
	return pr.GetUri()
}

// plexOnOff is an optional switch: absent leaves Plex's own.
func plexOnOff(b *bool) string {
	switch {
	case b == nil:
		return "As Plex has it"
	case *b:
		return "On"
	}
	return "Off"
}

// plexWindow is the maintenance window, by the clock.
func plexWindow(w *pb.PlexHourWindow) string {
	if w == nil {
		return "As Plex has it"
	}
	return fmt.Sprintf("%02d:00 to %02d:00", w.GetStartHour(), w.GetEndHour())
}

// plexRowSummary is the Settings row's line: where the server stands and
// how many libraries are declared.
func plexRowSummary(p PlexConfig) string {
	if p.Server == nil {
		return "Configured by cluster-plex's chart"
	}
	libs := fmt.Sprintf("%d libraries", len(p.Libraries))
	if len(p.Libraries) == 1 {
		libs = "1 library"
	}
	return plexServerStatus(p.Server).Title + " · " + libs
}

// plexList is a list's values, or what absent means.
func plexList(vs []string, none string) string {
	if len(vs) == 0 {
		return none
	}
	return strings.Join(vs, ", ")
}
