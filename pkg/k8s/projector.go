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

package k8s

import (
	"fmt"
	"strconv"
	"sync/atomic"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// Predicates as projections (the ADR-0025 batch, E2). A library kind is
// watched through its change feed, which holds no old object: it keeps a
// hash of each value a predicate compares and says which moved. Each
// predicate this file and predicates.go make is also a Projector, so a
// watch converts mechanically: it passes when the projections its
// predicates compare changed.

// FeedProjection is one value a predicate compares between an object's old
// and new state.
type FeedProjection struct {
	Name string
	Of   func(client.Object) string
}

// Projector is a predicate a feed source can answer without the old
// object: the values it compares, and whether an update passes given which
// of them changed. A create and a delete always pass.
type Projector interface {
	predicate.Predicate
	Projections() []FeedProjection
	PassesChanged(changed map[string]bool) bool
}

// projectionSeq names each field projection apart.
var projectionSeq atomic.Uint64

// fieldProjection is a predicate comparing one value of an object.
type fieldProjection struct {
	predicate.Predicate
	p           FeedProjection
	updatesOnly bool
}

func (f fieldProjection) UpdatesOnly() bool { return f.updatesOnly }

func (f fieldProjection) Projections() []FeedProjection              { return []FeedProjection{f.p} }
func (f fieldProjection) PassesChanged(changed map[string]bool) bool { return changed[f.p.Name] }

// projected is p, which compares of's value of an object, as a Projector.
func projected(p predicate.Predicate, name string, of func(client.Object) string) Projector {
	return fieldProjection{Predicate: p, p: FeedProjection{Name: name + "#" + strconv.FormatUint(projectionSeq.Add(1), 10), Of: of}}
}

// UpdatesOnly is implemented by a Projector that passes no create, delete or
// generic event, only an update that moved a value: the feed answers a
// created or deleted object with nothing for it, as the informer's predicate
// did, though a plain Projector's creates and deletes always pass.
type UpdatesOnly interface {
	UpdatesOnly() bool
}

// IsUpdatesOnly is whether pr passes no create or delete.
func IsUpdatesOnly(pr Projector) bool {
	u, ok := pr.(UpdatesOnly)
	return ok && u.UpdatesOnly()
}

// combined is And or Or over Projectors.
type combined struct {
	predicate.Predicate
	ps  []Projector
	all bool
}

func (c combined) Projections() []FeedProjection {
	var out []FeedProjection
	for _, p := range c.ps {
		out = append(out, p.Projections()...)
	}
	return out
}

// UpdatesOnly implements UpdatesOnly: an And passes no create when one member
// passes none; an Or passes none when every member passes none.
func (c combined) UpdatesOnly() bool {
	if len(c.ps) == 0 {
		return false
	}
	for _, p := range c.ps {
		if IsUpdatesOnly(p) == c.all {
			return c.all
		}
	}
	return !c.all
}

func (c combined) PassesChanged(changed map[string]bool) bool {
	for _, p := range c.ps {
		if p.PassesChanged(changed) != c.all {
			return !c.all
		}
	}
	return c.all
}

// combine is and/or of ps as a Projector when every one is.
func combine(p predicate.Predicate, ps []predicate.Predicate, all bool) predicate.Predicate {
	out := make([]Projector, 0, len(ps))
	for _, q := range ps {
		pr, ok := q.(Projector)
		if !ok {
			return p
		}
		out = append(out, pr)
	}
	return combined{Predicate: p, ps: out, all: all}
}

// ProjectorOf is preds, a watch's predicates (all must pass), as one
// Projector, and false when one is not a Projector. No predicate passes
// every update.
func ProjectorOf(preds []predicate.Predicate) (Projector, bool) {
	ps := make([]Projector, 0, len(preds))
	for _, q := range preds {
		pr, ok := q.(Projector)
		if !ok {
			return nil, false
		}
		ps = append(ps, pr)
	}
	if len(ps) == 0 {
		return combined{Predicate: predicate.Funcs{}, all: true}, true
	}
	return combined{Predicate: predicate.And(preds...), ps: ps, all: true}, true
}

// valueOf is a comparable value as a projection's string.
func valueOf[T comparable](v T) string { return fmt.Sprintf("%#v", v) }
