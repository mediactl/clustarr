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

// Package notify posts library events to a webhook (the typed-columns design
// 2026-12-03, phase 2): the manager's leader holds a durable consumer on the
// library events (events.FilterLibraryEvents) and, for each one that matches
// a configured rule, POSTs a small JSON message to a URL read from a Secret.
// It is the proving consumer of the event outbox, and a real one: a transcode
// that failed, a download that did.
//
// Delivery is at least once: a post whose answer was lost is made again, so
// the receiver treats a message as idempotent (its version says which write
// it is). A webhook that is away is retried on the consumer's backoff, about
// 80 minutes across six deliveries, then the notice is dead-lettered.
package notify

import (
	"fmt"
	"strings"

	"github.com/mediactl/clustarr/pkg/events/schema"
)

// Rule selects the events to post: a kind's event moving to a value.
type Rule struct {
	// Kind is the library kind ("MediaFile"), compared as written.
	Kind string
	// Event is the registry's event name ("transcode-phase").
	Event string
	// New is the value the column moved to ("Failed"); empty is any move.
	New string
}

// ParseRule reads "<kind>/<event>" or "<kind>/<event>=<new value>".
func ParseRule(s string) (Rule, error) {
	head, value, _ := strings.Cut(s, "=")
	kind, event, ok := strings.Cut(head, "/")
	if !ok || kind == "" || event == "" || strings.Contains(event, "/") {
		return Rule{}, fmt.Errorf("notify: rule %q: want <kind>/<event> or <kind>/<event>=<new value>", s)
	}
	return Rule{Kind: kind, Event: event, New: value}, nil
}

// String is the rule as ParseRule reads it.
func (r Rule) String() string {
	if r.New == "" {
		return r.Kind + "/" + r.Event
	}
	return r.Kind + "/" + r.Event + "=" + r.New
}

// Matches is true when the event is the rule's kind and event and, if the
// rule names a value, moved to it.
func (r Rule) Matches(e schema.LibraryEvent) bool {
	return r.Kind == e.Kind && r.Event == e.Event && (r.New == "" || r.New == e.New)
}

// ParseRules reads each rule and refuses the first that does not parse.
func ParseRules(specs []string) ([]Rule, error) {
	rules := make([]Rule, 0, len(specs))
	for _, s := range specs {
		r, err := ParseRule(s)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, nil
}
