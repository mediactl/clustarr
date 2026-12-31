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

// Package list is a person's list for one library: the record of section 7 of
// the recommendation engine design (ADR-0034) and the pure function that makes
// it from their signals, their taste and the library's model. It asks no model
// and reads no clock. pkg/recommend/serve is the one filter between a record
// and whoever shows it, and pkg/recommend/rows cuts a person's rows from it.
package list

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// Bucket is the KV bucket of the lists, one record for each person and
// library.
const Bucket = events.BucketRecommendLists

// Key is a record's key in Bucket, "<account>.<library>". A library's name may
// hold a space or another character a key may not, so it is written as
// events.KVKeyToken writes it.
func Key(account int64, library string) string {
	return strconv.FormatInt(account, 10) + "." + events.KVKeyToken(library)
}

// The sources a whole list is made by (section 5.2): Record.Source.
const (
	SourceJoin     = "join"
	SourceDeclared = source.Declared
	SourceArrivals = source.Arrivals
	SourcePopular  = source.Popular
)

// Record is one person's list for one library.
type Record struct {
	Account int64          `json:"account"`
	Library string         `json:"library"`
	Kind    recommend.Kind `json:"kind"`
	BuiltAt time.Time      `json:"builtAt"`
	// Model is the version of the library's model, "" for a list made with
	// none; Encoder what made its content table, "" with none.
	Model   string `json:"model"`
	Encoder string `json:"encoder"`
	// Crowd says that what the public liked together speaks for a title of
	// the list: the model has a table of it (linear.EASE or linear.Walk) and
	// the person a like with a row there. Without it the list is the
	// provider's votes and a little content.
	Crowd bool `json:"crowd,omitempty"`
	// Config is merge.Options.Digest: the sources and every number of the join.
	Config string `json:"config"`
	// Signals is the revision of the person's signals record it was made from.
	Signals uint64 `json:"signals"`
	// Source says what ordered the list: one of the Source constants. The
	// source label of the picks counters reads it.
	Source  string         `json:"source"`
	History source.History `json:"history"`
	// Entries are the titles, best first.
	Entries []merge.Entry `json:"entries"`
}

// Read is the record in kv (Bucket); false for none.
func Read(ctx context.Context, kv events.KV, account int64, library string) (Record, bool, error) {
	e, err := kv.Get(ctx, Key(account, library))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("list: the list of %d: %w", account, err)
	}
	var r Record
	if err := json.Unmarshal(e.Value, &r); err != nil {
		// A record that does not decode is none: the next build writes over it.
		return Record{}, false, nil //nolint:nilerr // see above
	}
	return r, true, nil
}

// Put writes the record whole: the list task is its one writer.
func Put(ctx context.Context, kv events.KV, r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := kv.Put(ctx, Key(r.Account, r.Library), b); err != nil {
		return fmt.Errorf("list: write the list of %d: %w", r.Account, err)
	}
	return nil
}

// Library is what a (model, catalog) pair says of one library's titles. titles
// is the whole catalog; only those on the server in library are read. A nil
// model (none trained yet) is stood in for by one that holds the library's
// titles and no table, so the list is made from the prior alone (section 12).
// lastDay is the day of the dataset's last rating, zero with no dataset.
//
// A title the model does not hold is in no list until the model is trained
// again. The result does not change and may be kept for as long as the model
// and the catalog stand.
func Library(m *linear.Model, kind recommend.Kind, library string, titles []recommend.Title, lastDay time.Time) (*source.Library, error) {
	var own []recommend.Title
	for _, t := range titles {
		if inLibrary(t, library, kind) {
			own = append(own, t)
		}
	}
	if m == nil {
		var ids []int32
		for _, t := range own {
			if t.TmdbID > 0 && t.TmdbID <= math.MaxInt32 {
				ids = append(ids, int32(t.TmdbID))
			}
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		var err error
		if m, err = linear.New(time.UnixMilli(0), ids, make([]uint32, len(ids))); err != nil {
			return nil, fmt.Errorf("list: a library with no model: %w", err)
		}
	}
	return source.NewLibrary(m, kind, own, lastDay), nil
}

func inLibrary(t recommend.Title, library string, kind recommend.Kind) bool {
	return t.OnServer && t.Section == library && t.Kind == kind
}

// Input is everything one list is made from.
type Input struct {
	// Taste is the person's, as the settle task has it: what a positive, a
	// negative and a candidate are is its say.
	Taste recommend.Taste
	// Signals is their record, for the declared profile and the evidence; and
	// Revision the revision it was read at.
	Signals  signals.Record
	Revision uint64
	// Library is the Plex library, and Source what Library returned for it.
	Library string
	Source  *source.Library
	// Encoder names what made the model's content table, "" with no model.
	Encoder string
	Options merge.Options
	Now     time.Time
}

// Build makes a person's list of a library (section 5). The source follows
// section 5.2: the join for a person with recommend.MinEvidence titles of the
// library or more; under that, their declared likes where a candidate matches
// one; the join still for one with a positive; and for a person with nothing,
// the newest arrivals, or the most voted where no title is dated.
//
// Only Taste.Candidates are ever listed, and of the declared profile only the
// likes are read here: sex, region and politics rule nothing out and move
// nothing.
func Build(in Input) Record {
	lib := in.Source
	kind := lib.Kind()
	var likes []string
	if pr := in.Signals.Profile; pr != nil {
		likes = pr.Likes
	}
	person, history := lib.PersonFrom(in.Taste.Watched(), in.Taste.Candidates(in.Library, kind), likes)
	evidence := in.Signals.EvidenceIn(func(id string) bool {
		t, ok := in.Taste.Title(id)
		return ok && inLibrary(t, in.Library, kind)
	})

	join := merge.Input{Person: person}
	by := SourceJoin
	if evidence < recommend.MinEvidence {
		switch {
		case declares(person):
			by = SourceDeclared
			join.Fallback = make([]float32, lib.Len())
			lib.DeclaredOrder(person.Declared, person.Candidates, join.Fallback)
		case len(person.Positives) == 0 && evidence == 0:
			by = SourceArrivals
			join.Fallback = make([]float32, lib.Len())
			lib.ArrivalsOrder(person.Candidates, join.Fallback)
			if !slices.ContainsFunc(join.Fallback, func(v float32) bool { return v > 0 }) {
				by = SourcePopular
				lib.PopularOrder(person.Candidates, join.Fallback)
			}
		}
	}
	m := merge.New(lib, in.Options)
	r := Record{
		Account: in.Signals.Account, Library: in.Library, Kind: kind, BuiltAt: in.Now.UTC(),
		Encoder: in.Encoder, Config: in.Options.Digest(), Signals: in.Revision, Source: by, History: history,
		Entries: m.List(join, m.NewScratch()),
	}
	if model := lib.Model(); len(model.Tables()) > 0 {
		r.Model = strconv.FormatInt(model.Built().UnixMilli(), 10)
		r.Crowd = slices.ContainsFunc(r.Entries, func(e merge.Entry) bool { return e.Parts.Crowd > 0 })
	}
	return r
}

// Orders says l alone orders the collection d's titles (the recommendation
// engine design, section 7). It does not where d carries a prompt, which the
// list knows nothing of, nor where no crowd speaks in l: that list is the
// provider's votes and a little content, which would trade picks chosen for a
// person for the most voted. A library whose ratings were never fetched still
// trains a model of content alone, and a person who has liked nothing the
// public rated has no crowd in a library that has one. There the model's turn
// chooses and orders them, and the rows are formed by likeness (rows.Make).
// The list task and the turn both ask it.
//
// Crowd alone is not enough: a record written before 2026-12-31 has it
// wherever the library had a crowd table, so an entry must show the crowd too.
func Orders(d recommend.Declared, l Record) bool {
	return !d.Prompted() && l.Crowd &&
		slices.ContainsFunc(l.Entries, func(e merge.Entry) bool { return e.Parts.Crowd > 0 })
}

// declares says a candidate matches one of the person's declared likes.
func declares(p source.Person) bool {
	for i, ok := range p.Declared {
		if ok && p.Candidates[i] {
			return true
		}
	}
	return false
}
