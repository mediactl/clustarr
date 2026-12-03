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

package events

import (
	"strconv"
	"strings"
	"time"
)

// The library's change signals (the data service design's §5, phase 5;
// owner, 2026-12-03: "Go ahead with the setup including the JetStream
// relay"). The library store's feed (library.change, written by each kind
// table's trigger, in commit order per kind) stays the one source of
// order; the manager's leader relays it here, one message per change, for
// whatever runs outside the manager: a consumer binds a durable consumer
// of its own to this stream instead of reading the store's tables or
// holding a LISTEN connection.
//
// A message is a signal, not the object: the kind, the key, the version
// (the kind's feed sequence: the object's resourceVersion) and what
// happened. A consumer reads the object it needs through the data service
// or the store. Each kind has its own subject, in the feed's order.
const (
	// StreamLibrary holds the relayed changes.
	StreamLibrary = "CLUSTARR_LIBRARY"
	// FilterAllLibrary is every kind's subject.
	FilterAllLibrary = "clustarr.library.>"
)

// LibrarySubject is a library kind's subject, clustarr.library.<kind>, the
// kind lowercased ("mediafile").
func LibrarySubject(kind string) string {
	return "clustarr.library." + tok(strings.ToLower(kind))
}

// FilterLibraryEvents is every kind's event subjects,
// clustarr.library.<kind>.<event>: four tokens, which a kind's change
// subject (three) never matches.
const FilterLibraryEvents = "clustarr.library.*.*"

// LibraryEventSubject is the subject of one watched column of a kind
// (events are named in the library registry, pkg/library/typed.go):
// clustarr.library.<kind>.<event>, both lowercased tokens.
func LibraryEventSubject(kind, event string) string {
	return LibrarySubject(kind) + "." + tok(strings.ToLower(event))
}

// MsgIDForLibraryEvent is a relayed event's Msg-Id,
// "library/<kind>/event/<seq>": the outbox's sequence is unique, and within
// a kind it is commit order, so a republish after a restart is absorbed in
// the duplicate window.
func MsgIDForLibraryEvent(kind string, seq int64) string {
	return "library/" + kind + "/event/" + strconv.FormatInt(seq, 10)
}

// MsgIDForLibraryChange is a relayed change's Msg-Id,
// "library/<kind>/<seq>": a kind's sequence numbers are its feed's, unique,
// so a relay that publishes a change again (a restart from its last
// recorded position, a leader handing over) is absorbed inside the
// stream's duplicate window.
func MsgIDForLibraryChange(kind string, seq int64) string {
	return "library/" + kind + "/" + strconv.FormatInt(seq, 10)
}

// MsgIDForLibraryRelist is a relist marker's Msg-Id,
// "library/<kind>/relist/<head>".
func MsgIDForLibraryRelist(kind string, head int64) string {
	return "library/" + kind + "/relist/" + strconv.FormatInt(head, 10)
}

// Library stream limits. A change is a few hundred bytes; talos's library
// wrote about 39,000 a day after its cutover (2026-11-26 to 12-03), so a
// day is some 15 MB and the stream's bytes are a bound on a burst (a whole
// library's first pass), not on a day.
const (
	// libraryMaxAge is how long a change stays: a consumer away longer
	// finds the oldest message past its position and relists.
	libraryMaxAge = 24 * time.Hour
	// libraryMaxBytes bounds the stream.
	libraryMaxBytes = 256 * MiB
	// libraryDuplicates is the Msg-Id window: longer than a leader's
	// handover and the relay's recording period together, so a change
	// republished after either is absorbed.
	libraryDuplicates = 10 * time.Minute
)

// libraryStream is StreamLibrary's declaration: limits retention (any
// number of consumers each read it at their own pace), oldest discarded,
// replicated with the bus.
func libraryStream() StreamSpec {
	return StreamSpec{
		Name:        StreamLibrary,
		Description: "Library-kind change signals relayed from the library store's feed.",
		Subjects:    []string{FilterAllLibrary},
		Retention:   RetentionLimits,
		Storage:     StorageFile,
		Discard:     DiscardOld,
		MaxAge:      libraryMaxAge,
		MaxBytes:    libraryMaxBytes,
		Duplicates:  libraryDuplicates,
		Replicas:    3,
	}
}
