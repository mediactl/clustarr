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

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const (
	// keepEvery is how often the keeper looks at the recommended
	// collections: an answer the agent wrote, or a changed spec, is applied
	// within it.
	keepEvery = 2 * time.Minute
	// ForgetAfter is how long an answer stands with no collection before
	// the keeper deletes it. A pass reads the collections once, when it
	// starts, and a collection made after that (a person's, by the pass
	// itself; anybody's, by somebody at the ui) is declared to the agent
	// from a reading of its own: asked for and answered before the pass
	// ends, in milliseconds where no model is asked, its answer has no
	// collection the pass knows. Longer than two passes apart, so a pass
	// that read the collection has been through before the answer is due.
	ForgetAfter = 5 * time.Minute
	// peopleTTL is how long the keeper trusts its reading of who the
	// signals' accounts are (a username and whether it is the owner).
	peopleTTL = 5 * time.Minute
)

// Collections keeps every recommended PlexCollection (spec.recommended, the
// recommender design, 2026-12-16, §9). It asks no model: the recommend
// agent's turns write each collection's picks to clustarr-recommend, and
// the keeper applies them as spec.members under its own field manager, less
// every title one of the collection's people may no longer be shown
// (serve.View.Shows), so a watched title leaves within a minute whether or
// not anything has been written again. The
// collection's rows beside Top picks are children.go's.
type Collections struct {
	// Client lists and applies PlexCollections, and reads Movies and
	// Series by the data service's lookup.External index.
	Client    client.Client
	Namespace string
	// Signals is clustarr-recommend-signals, which says who the people are
	// and what each touched; Picks is clustarr-recommend.
	Signals events.KV
	Picks   events.KV
	// Catalog is clustarr-recommend-catalog, read for what a title is when a
	// pick is checked against what its people may still be shown (shows).
	Catalog events.KV
	Clock   func() time.Time
	// Library says where each title is: the catalog pass's index
	// (*Catalog in production). Nil, or not Indexed, the evidence gate is
	// unknown and the keeper neither makes nor deletes a person's
	// collection.
	Library Library

	// readMu is held through a reading of the people: two readers never
	// store over one another, the older reading last.
	readMu sync.Mutex
	mu     sync.Mutex
	// people are the signals' accounts as of peopleAt, and gate is what
	// that reading knew of their evidence: the two are one reading, handed
	// out together, and a keeping asks nothing of a later one.
	people   []signals.Record
	peopleAt time.Time
	gate     *gate
	// touched are the accounts whose collections the next wake keeps.
	touched map[int64]bool
	wake    chan struct{}
	// stray is, for each answer the last pass found with no collection,
	// when a pass first found it so.
	stray map[string]time.Time
}

// Library is the catalog's index of the last complete pass.
type Library interface {
	// Indexed says a complete pass has been through the library.
	Indexed() bool
	// Place is the section and kind of an on-server title.
	Place(id string) (section string, kind recommend.Kind, ok bool)
	// Liked is how many on-server titles of section and kind match one of
	// likes.
	Liked(section string, kind recommend.Kind, likes []string) int
	// Unplaced says the last pass could not read the title and no pass
	// has placed it: it may be on the server.
	Unplaced(id string) bool
}

// place is a Plex library and what kind of title it holds.
type place struct {
	section string
	kind    recommend.Kind
}

// kindOf is the kind of title an item type names.
func kindOf(t catalogv1.PlexItemType) recommend.Kind {
	if t == catalogv1.PlexItemShow {
		return recommend.KindSeries
	}
	return recommend.KindMovie
}

// indexed says the catalog has been through the whole library: a reading
// of the people taken now can count their evidence.
func (c *Collections) indexed() bool {
	return c.Library != nil && c.Library.Indexed()
}

// gate is what one reading of the signals knew of people's evidence. It is
// read with the people and handed out with them: whoever asks whether a
// person is listed asks the reading that named the person, never the
// catalog as it is a moment later (a pass that ends between the reading
// and the question would turn "not read" into "no evidence", and every
// collection that names people would be emptied).
type gate struct {
	// indexed says the reading counted evidence through an indexed
	// Library; known, that it also read every record.
	indexed, known bool
	// evidence is, for each account of the reading, how many titles of
	// each library and kind they touched or want.
	evidence map[int64]map[place]int32
	// unsure are the accounts with evidence on a title the index could not
	// place: they may have more than was counted.
	unsure  map[int64]bool
	library Library
}

// listed says whether p has a collection of library and itemType (§4.1 of
// the personal collections design): at least recommend.MinEvidence titles
// of it touched or wanted, or a declared like that recommend.MinLiked
// on-server titles of it match. known is false when the reading cannot
// say: it went through no index, it could not read every record, it did
// not hold p, or p is below the bar with evidence on a title the index
// could not place. Then nothing is made and nothing is deleted.
func (g *gate) listed(p signals.Record, library string, itemType catalogv1.PlexItemType) (evidence int32, liked, listed, known bool) {
	if g == nil || !g.known {
		return 0, false, false, false
	}
	counts, ok := g.evidence[p.Account]
	if !ok {
		return 0, false, false, false
	}
	evidence = counts[place{library, kindOf(itemType)}]
	if p.Profile != nil && len(p.Profile.Likes) > 0 {
		liked = g.library.Liked(library, kindOf(itemType), p.Profile.Likes) >= recommend.MinLiked
	}
	listed = evidence >= recommend.MinEvidence || liked
	if !listed && g.unsure[p.Account] {
		return evidence, liked, false, false
	}
	return evidence, liked, listed, true
}

// Touch wakes the keeper for account's collections: the person's signals
// changed, so a title they watched must leave them within a minute.
func (c *Collections) Touch(account int64) {
	c.mu.Lock()
	if c.touched == nil {
		c.touched = map[int64]bool{}
	}
	c.touched[account] = true
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	w := c.wake
	// Their signals changed: who they are to a collection may have (a
	// person the keeper has not met), and what they have as evidence has.
	// The reading is taken again, or a person a play has just listed would
	// wait out peopleTTL below the bar.
	c.people = nil
	c.mu.Unlock()
	select {
	case w <- struct{}{}:
	default:
	}
}

// Run keeps the collections every keepEvery, and a touched person's at
// once, until ctx ends.
func (c *Collections) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	c.mu.Lock()
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	wake := c.wake
	c.mu.Unlock()
	t := time.NewTicker(keepEvery)
	defer t.Stop()
	log := logging.FromContext(ctx)
	if err := c.Once(ctx); err != nil && ctx.Err() == nil {
		log.WarnContext(ctx, "recommend: the recommended collections were not kept", "err", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := c.Once(ctx); err != nil && ctx.Err() == nil {
				log.WarnContext(ctx, "recommend: the recommended collections were not kept", "err", err)
			}
		case <-wake:
			c.mu.Lock()
			who := c.touched
			c.touched = nil
			c.mu.Unlock()
			if err := c.keep(ctx, who); err != nil && ctx.Err() == nil {
				log.WarnContext(ctx, "recommend: a touched person's collections were not kept", "err", err)
			}
		}
	}
}

// Once keeps every recommended collection once, and forgets the picks of
// collections that have been gone for ForgetAfter.
func (c *Collections) Once(ctx context.Context) error {
	return c.keep(ctx, nil)
}

// keep keeps the recommended collections that name one of who, or all of
// them when who is nil.
func (c *Collections) keep(ctx context.Context, who map[int64]bool) (err error) {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.controller"), "recommend.collections.Once")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	var list catalogv1.PlexCollectionList
	if err := c.Client.List(ctx, &list, client.InNamespace(c.Namespace)); err != nil {
		return fmt.Errorf("recommend: PlexCollections: %w", err)
	}
	people, g, err := c.peopleNow(ctx)
	if err != nil {
		return err
	}
	if !g.known {
		var declared int
		for i := range list.Items {
			if list.Items[i].Spec.Recommended != nil {
				declared++
			}
		}
		logging.FromContext(ctx).InfoContext(ctx, "recommend: people's collections wait for a complete catalog pass",
			"recommended", declared, "people", len(people))
	}
	var deleted map[string]bool
	if who == nil {
		// What is made here is kept from the next pass on: the cache has
		// not read it back yet.
		if deleted, err = c.everyone(ctx, list.Items, people, g); err != nil {
			return err
		}
	}
	live := map[string]bool{}
	var cols, declarations []*catalogv1.PlexCollection
	for i := range list.Items {
		pc := &list.Items[i]
		if pc.Spec.Recommended == nil || pc.DeletionTimestamp != nil || deleted[pc.Name] {
			continue
		}
		if forEveryone(pc) {
			// A declaration for each person holds no titles and is asked
			// for none: an answer under its name is forgotten below, in
			// time.
			declarations = append(declarations, pc)
			continue
		}
		live[string(pc.UID)] = true
		if who != nil && !slices.ContainsFunc(accountsOf(pc, people), func(a int64) bool { return who[a] }) {
			continue
		}
		cols = append(cols, pc)
	}
	var errs []error
	if who == nil {
		if err := c.forget(ctx, live); err != nil {
			return err
		}
		for _, pc := range declarations {
			if err := c.release(ctx, pc); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", pc.Name, err))
			}
		}
	}
	for _, pc := range cols {
		if err := c.Keep(ctx, pc, people, g); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", pc.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Declared is every recommended PlexCollection as the recommend agent needs
// it, with its people resolved to accounts.
func (c *Collections) Declared(ctx context.Context) ([]recommend.Declared, error) {
	var list catalogv1.PlexCollectionList
	if err := c.Client.List(ctx, &list, client.InNamespace(c.Namespace)); err != nil {
		return nil, fmt.Errorf("recommend: PlexCollections: %w", err)
	}
	people, g, err := c.peopleNow(ctx)
	if err != nil {
		return nil, err
	}
	var out []recommend.Declared
	for i := range list.Items {
		pc := &list.Items[i]
		if pc.Spec.Recommended == nil || pc.DeletionTimestamp != nil || forEveryone(pc) {
			continue
		}
		d := declaredOf(pc, people)
		// A person with no list is chosen nothing for; a collection of
		// nobody is none. A person the reading cannot say it of stays.
		d.Accounts = slices.DeleteFunc(d.Accounts, func(a int64) bool {
			_, _, listed, known := g.listed(recordOf(people, a), pc.Spec.Library, pc.Spec.ItemType)
			return known && !listed
		})
		if len(d.Accounts) == 0 && len(accountsOf(pc, people)) > 0 {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

// declaredOf is pc as the agent needs it.
func declaredOf(pc *catalogv1.PlexCollection, people []signals.Record) recommend.Declared {
	r := pc.Spec.Recommended
	kind := recommend.KindMovie
	if pc.Spec.ItemType == catalogv1.PlexItemShow {
		kind = recommend.KindSeries
	}
	limit := int(r.Limit)
	if limit <= 0 || limit > recommend.MaxLimit {
		limit = recommend.MaxLimit
	}
	return recommend.Declared{
		UID: string(pc.UID), Namespace: pc.Namespace, Name: pc.Name,
		Section: pc.Spec.Library, Kind: kind, Limit: limit, Rows: rowsOf(pc),
		Prompt: r.Prompt, URL: r.URL, Model: r.Model,
		Accounts: accountsOf(pc, people),
	}
}

// accountsOf are the accounts pc is for: the people spec.recommended.users
// names, without regard to case, by plex.tv username or, for a member of
// the owner's Plex Home that has none, by the name the Home gives them
// (recommend.PersonName, as the feed wrote it); naming nobody is the
// server owner's. Only the managed are given a collection (§5.10): for a
// share no PlexUser declares, a Home member's among them, clustarr can
// neither hide other people's rows nor read the content rating they are
// held to.
func accountsOf(pc *catalogv1.PlexCollection, people []signals.Record) []int64 {
	want := map[string]bool{}
	for _, u := range pc.Spec.Recommended.Users {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" {
			want[u] = true
		}
	}
	var out []int64
	for _, p := range people {
		if !p.Owner && !p.Managed {
			continue
		}
		if (len(want) == 0 && p.Owner) || want[strings.ToLower(p.Username)] {
			out = append(out, p.Account)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// recordOf is the record of account in people; one with only the account
// for a person the signals do not know.
func recordOf(people []signals.Record, account int64) signals.Record {
	for _, p := range people {
		if p.Account == account {
			return p
		}
	}
	return signals.Record{Account: account}
}

// peopleNow is every person the signals know and what that reading knew of
// their evidence, read at most every peopleTTL; a reading taken before the
// catalog was through the library is taken again once it is. A record that
// cannot be read fails the reading; one that does not decode leaves the
// gate unknown: who a collection is for is not all known, and a person the
// reading does not name is not a person who is gone.
func (c *Collections) peopleNow(ctx context.Context) ([]signals.Record, *gate, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	now := c.now()
	c.mu.Lock()
	people, g, at := c.people, c.gate, c.peopleAt
	c.mu.Unlock()
	if people != nil && g != nil && now.Sub(at) < peopleTTL && (g.indexed || !c.indexed()) {
		return people, g, nil
	}
	lib := c.Library
	indexed := c.indexed()
	recs, undecodable, err := signals.AllCounted(ctx, c.Signals)
	if err != nil {
		return nil, nil, err
	}
	if undecodable > 0 {
		logging.FromContext(ctx).WarnContext(ctx, "recommend: signals records do not decode: nobody's collection is made or deleted until they do",
			"records", undecodable)
	}
	g = &gate{indexed: indexed, known: indexed && undecodable == 0, library: lib}
	evidence, unsure := map[int64]map[place]int32{}, map[int64]bool{}
	out := make([]signals.Record, len(recs))
	for i, r := range recs {
		// Who a person is, what their share lets them play and what they
		// declared, not what they watched: the entries are read again for
		// each keeping. What they touched or want is counted by library
		// and kind, through the catalog's index.
		out[i] = signals.Record{Account: r.Account, Local: r.Local, Username: r.Username, Owner: r.Owner, Home: r.Home, Managed: r.Managed, Access: r.Access, Profile: r.Profile}
		if !indexed {
			continue
		}
		counts := map[place]int32{}
		for _, e := range r.Entries {
			if !e.Evidence() {
				continue
			}
			if section, kind, ok := lib.Place(e.ID); ok {
				counts[place{section, kind}]++
			} else if lib.Unplaced(e.ID) {
				unsure[r.Account] = true
			}
		}
		evidence[r.Account] = counts
	}
	g.evidence, g.unsure = evidence, unsure
	c.mu.Lock()
	c.people, c.peopleAt, c.gate = out, now, g
	c.mu.Unlock()
	return out, g, nil
}

// Keep applies pc's picks as its members, less what its people have
// touched, and keeps its rows.
func (c *Collections) Keep(ctx context.Context, pc *catalogv1.PlexCollection, people []signals.Record, g *gate) error {
	uid := string(pc.UID)
	picks, err := c.picks(ctx, uid)
	if err != nil {
		return err
	}
	// Whether anyone the collection is for has a list: with none the
	// collection holds nothing and its rows are none, and the person's row
	// label stays on it, so what Plex still holds is shown to nobody else.
	accounts := accountsOf(pc, people)
	standing, anyListed, known := g.standing(pc, people, accounts)
	if len(accounts) > 0 && known && !anyListed {
		if _, err := c.apply(ctx, pc, nil); err != nil {
			return err
		}
		held := &recommend.Picks{}
		if len(accounts) == 1 {
			held.Account = accounts[0]
		}
		if err := c.children(ctx, pc, held, nameOf(held, people), nil, "", nil); err != nil {
			return err
		}
		return c.peopleStatus(ctx, pc, standing, known, 0)
	}
	var chosen []recommend.Pick
	var shows showing
	if picks != nil {
		if shows, err = c.shows(ctx, pc, accounts, picks); err != nil {
			return err
		}
		for _, p := range picks.Picks {
			if shows("", p) {
				chosen = append(chosen, p)
			}
		}
	}
	certs, err := c.apply(ctx, pc, chosen)
	if err != nil {
		return err
	}
	allow := allowed(pc, people)
	if err := c.children(ctx, pc, picks, nameOf(picks, people), allow, contentRatingOf(allow, certs), shows); err != nil {
		return err
	}
	return c.peopleStatus(ctx, pc, standing, known, len(certs))
}

// nameOf is the name of the one person picks were chosen for, as the feed
// wrote it (recommend.PersonName), "" when they are for no one person or
// the signals do not know them.
func nameOf(picks *recommend.Picks, people []signals.Record) string {
	if picks == nil || picks.Account == 0 {
		return ""
	}
	for _, p := range people {
		if p.Account == picks.Account {
			return p.Username
		}
	}
	return ""
}

// allowed are the lists of content ratings the people of pc are held to,
// one for each of them whose share plays only the ratings it lists, in the
// order of their accounts.
func allowed(pc *catalogv1.PlexCollection, people []signals.Record) [][]string {
	lib := "movie"
	if pc.Spec.ItemType == catalogv1.PlexItemShow {
		lib = "show"
	}
	access := map[int64]*signals.Access{}
	for _, p := range people {
		access[p.Account] = p.Access
	}
	var out [][]string
	for _, account := range accountsOf(pc, people) {
		if a := access[account]; a != nil && len(a.AllowRatings[lib]) > 0 {
			out = append(out, a.AllowRatings[lib])
		}
	}
	return out
}

// contentRatingOf is the content rating a collection carries for people held to
// the lists allow, "" for none of them: the first of certs, its titles'
// certifications in their order, that every list holds, as the first list
// spells it. Plex shows a person whose share lists ratings only the
// collections whose own rating is one of them, and gives a collection
// none, so without it their own row is not shown to them.
//
// talos, 2026-12-16: a Home member under a restriction profile was given
// three collections of nothing but titles rated G, TV-G and TV-Y, and
// Plex listed them no collection and answered 404 for their own; with the
// rating on each they have all three on their Home.
func contentRatingOf(allow [][]string, certs []string) string {
	if len(allow) == 0 {
		return ""
	}
	spelt := func(list []string, cert string) (string, bool) {
		for _, r := range list {
			if strings.EqualFold(r, cert) {
				return r, true
			}
		}
		return "", false
	}
	for _, cert := range certs {
		if cert == "" {
			continue
		}
		every := true
		for _, list := range allow[1:] {
			if _, ok := spelt(list, cert); !ok {
				every = false
				break
			}
		}
		if r, ok := spelt(allow[0], cert); ok && every {
			return r
		}
	}
	return ""
}

// certification is the content rating the library holds for a Movie or a
// Series, the one a share's rating filter is read against (the catalog's).
func certification(obj client.Object) string {
	switch o := obj.(type) {
	case *catalogv1.Movie:
		if o.Status.Metadata != nil {
			return o.Status.Metadata.Certification
		}
	case *catalogv1.Series:
		if o.Status.Metadata != nil {
			return o.Status.Metadata.Certification
		}
	}
	return ""
}

// showing says whether a pick of the row key ("" for Top picks) may still be
// shown to the collection's people.
type showing func(row string, p recommend.Pick) bool

// shows checks picks against what each of accounts may be shown now
// (serve.View.Shows): not touched, still in the collection's library, played
// by their share and matching none of their avoids. A title that fails for one
// of several people is not shown.
//
// Where a title is comes from the catalog pass's index, which holds its
// reading through a Plex that answers with no sections; the rest from the
// catalog bucket. Before a pass has indexed the library, and with no Catalog,
// only what the people touched is left out.
func (c *Collections) shows(ctx context.Context, pc *catalogv1.PlexCollection, accounts []int64, picks *recommend.Picks) (showing, error) {
	records := make([]*signals.Record, 0, len(accounts))
	for _, a := range accounts {
		rec, ok, err := signals.Read(ctx, c.Signals, a)
		if err != nil {
			return nil, err
		}
		if ok {
			records = append(records, &rec)
		}
	}
	if c.Catalog == nil || !c.indexed() {
		touched := map[string]bool{}
		for _, r := range records {
			for _, e := range r.Entries {
				if e.Touched() {
					touched[e.ID] = true
				}
			}
		}
		return func(_ string, p recommend.Pick) bool { return !touched[recommend.TitleID(p.Kind, p.TmdbID)] }, nil
	}
	section, kind := pc.Spec.Library, kindOf(pc.Spec.ItemType)
	all := slices.Clone(picks.Picks)
	for _, row := range picks.Rows {
		all = append(all, row.Picks...)
	}
	if picks.Far != nil {
		all = append(all, picks.Far.Picks...)
	}
	titles := map[string]recommend.Title{}
	// unknown are titles the index places that the catalog cannot describe.
	unknown := map[string]bool{}
	for _, p := range all {
		id := recommend.TitleID(p.Kind, p.TmdbID)
		if _, ok := titles[id]; ok || id == "" {
			continue
		}
		// Gone from the library only on the index's word: it places the
		// title in another, or nowhere.
		at, placed, ok := c.Library.Place(id)
		switch {
		case ok && (at != section || placed != kind):
			continue
		case !ok && !c.Library.Unplaced(id):
			continue
		}
		var t recommend.Title
		e, err := c.Catalog.Get(ctx, recommend.CatalogKey(p.Kind, p.TmdbID))
		switch {
		case errors.Is(err, events.ErrKeyNotFound):
			unknown[id] = true
			continue
		case err != nil:
			return nil, fmt.Errorf("recommend: the catalog's %s: %w", id, err)
		case json.Unmarshal(e.Value, &t) != nil:
			unknown[id] = true
			continue
		}
		t.Section, t.Kind, t.OnServer = section, kind, true
		titles[id] = t
	}
	title := func(id string) (recommend.Title, bool) { t, ok := titles[id]; return t, ok }
	if len(records) == 0 {
		records = append(records, nil)
	}
	return func(row string, p recommend.Pick) bool {
		id := recommend.TitleID(p.Kind, p.TmdbID)
		for _, r := range records {
			// What the catalog cannot describe is held back only for having
			// been touched.
			if unknown[id] {
				if r != nil {
					if e, ok := r.Entry(id); ok && e.Touched() {
						return false
					}
				}
				continue
			}
			v := serve.View{Signals: r, Title: title}
			// Up next holds a series they watched through that a new season
			// has arrived of: it is theirs, and there to be shown.
			if row == rows.NextKey && r != nil {
				if e, ok := r.Entry(id); ok && !e.NewSeasonAt.IsZero() {
					without := *r
					without.Entries = slices.DeleteFunc(slices.Clone(r.Entries), func(x signals.Entry) bool { return x.ID == id })
					v.Signals = &without
				}
			}
			if !v.Shows(section, kind, id) {
				return false
			}
		}
		return true
	}, nil
}

// apply declares chosen, those of them the library still holds, as pc's
// members; none releases them. It returns the members' certifications, in
// their order.
func (c *Collections) apply(ctx context.Context, pc *catalogv1.PlexCollection, chosen []recommend.Pick) ([]string, error) {
	limit := int(pc.Spec.Recommended.Limit)
	if limit <= 0 {
		limit = recommend.MaxLimit
	}
	member := "Movie"
	if pc.Spec.ItemType == catalogv1.PlexItemShow {
		member = "Series"
	}
	var names, certs []string
	for _, p := range chosen {
		if len(names) == limit {
			break
		}
		obj, err := c.find(ctx, p.Kind, p.TmdbID)
		if err != nil {
			return nil, err
		}
		if obj != nil && !slices.Contains(names, obj.GetName()) {
			names = append(names, obj.GetName())
			certs = append(certs, certification(obj))
		}
	}
	// A list the library holds fewer than recommend.MinRowPicks titles of
	// is not shown: no members.
	if len(names) < recommend.MinRowPicks {
		names, certs = nil, nil
	}
	var have []string
	var haveSmart *catalogv1.PlexSmart
	if m := pc.Spec.Members; m != nil {
		for _, it := range m.Items {
			have = append(have, it.Name)
		}
		haveSmart = m.Smart
	}
	// A declaration that says smart is kept as smart: members apply with
	// members.smart, and what stands is the same only when both are.
	smart := pc.Spec.Recommended.Smart
	if slices.Equal(names, have) && (len(names) == 0 || equalSmart(smart, haveSmart)) {
		return certs, nil
	}
	spec := catalogac.PlexCollectionSpec()
	if len(names) > 0 {
		items := make([]*catalogac.PlexMemberApplyConfiguration, len(names))
		for i, n := range names {
			items[i] = catalogac.PlexMember().WithKind(member).WithName(n)
		}
		members := catalogac.PlexMembers().WithItems(items...)
		if smart != nil {
			members.WithSmart(catalogac.PlexSmart().WithUnwatched(smart.Unwatched))
		}
		spec.WithMembers(members)
	}
	if _, err := k8s.Apply(ctx, c.Client, k8s.ManagerCatalogRecommend, catalogac.PlexCollection(pc.Name, pc.Namespace).WithSpec(spec)); err != nil {
		return nil, fmt.Errorf("recommend: the members of %s: %w", pc.Name, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: collection members kept", "collection", pc.Name, "members", len(names))
	return certs, nil
}

// equalSmart says two smart settings are one: both none, or both set alike.
func equalSmart(a, b *catalogv1.PlexSmart) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Unwatched == b.Unwatched
}

// find is the library's Movie or Series of kind with TMDB id tmdb; nil for
// none.
func (c *Collections) find(ctx context.Context, kind recommend.Kind, tmdb int64) (client.Object, error) {
	var list client.ObjectList = &catalogv1.MovieList{}
	if kind == recommend.KindSeries {
		list = &catalogv1.SeriesList{}
	}
	return find(ctx, c.Client, c.Namespace, list, "tmdb", strconv.FormatInt(tmdb, 10))
}

// picks is the agent's answer for the collection with uid; nil for none
// or one that cannot be read.
func (c *Collections) picks(ctx context.Context, uid string) (*recommend.Picks, error) {
	e, err := c.Picks.Get(ctx, uid)
	if errors.Is(err, events.ErrKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("recommend: the picks of %s: %w", uid, err)
	}
	var p recommend.Picks
	if err := json.Unmarshal(e.Value, &p); err != nil {
		return nil, nil //nolint:nilerr // an unreadable answer is written again by the next turn
	}
	return &p, nil
}

// forget deletes the picks of collections that are no longer live, once
// they have stood so for ForgetAfter: never in the pass that first finds
// an answer with no collection, which may be the answer of a collection
// made since the pass read them.
func (c *Collections) forget(ctx context.Context, live map[string]bool) error {
	keys, err := c.Picks.Keys(ctx)
	if err != nil {
		return fmt.Errorf("recommend: the picks: %w", err)
	}
	now := c.now()
	stray := map[string]time.Time{}
	var due []string
	c.mu.Lock()
	for _, k := range keys {
		if live[k] {
			continue
		}
		since, seen := c.stray[k]
		if !seen {
			since = now
		}
		// One that is due and not deleted below is due at the next pass.
		stray[k] = since
		if now.Sub(since) >= ForgetAfter {
			due = append(due, k)
		}
	}
	c.stray = stray
	c.mu.Unlock()
	for _, k := range due {
		if err := c.Picks.Delete(ctx, k); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
			return fmt.Errorf("recommend: forget the picks of %s: %w", k, err)
		}
	}
	return nil
}

func (c *Collections) now() time.Time {
	if c.Clock != nil {
		return c.Clock()
	}
	return time.Now()
}
