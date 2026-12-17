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
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

const (
	// keepEvery is how often the keeper looks at the recommended
	// collections: an answer the agent wrote, or a changed spec, is applied
	// within it.
	keepEvery = 2 * time.Minute
	// peopleTTL is how long the keeper trusts its reading of who the
	// signals' accounts are (a username and whether it is the owner).
	peopleTTL = 5 * time.Minute
)

// Collections keeps every recommended PlexCollection (spec.recommended, the
// recommender design, 2026-12-16, §9). It asks no model: the recommend
// agent's turns write each collection's picks to clustarr-recommend, and
// the keeper applies them as spec.members under its own field manager, less
// every title one of the collection's people has touched, so a watched
// title leaves within a minute whether or not the model has answered. The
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
	Clock   func() time.Time

	mu sync.Mutex
	// people are the signals' accounts as of peopleAt.
	people   []signals.Record
	peopleAt time.Time
	// touched are the accounts whose collections the next wake keeps.
	touched map[int64]bool
	wake    chan struct{}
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
	// A person the keeper has not met may be named by a collection: read
	// the signals' people again.
	if !slices.ContainsFunc(c.people, func(r signals.Record) bool { return r.Account == account }) {
		c.people = nil
	}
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
// collections that are gone.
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
	people, err := c.peopleNow(ctx)
	if err != nil {
		return err
	}
	if who == nil {
		// What is made here is kept from the next pass on: the cache has
		// not read it back yet.
		if err := c.everyone(ctx, list.Items, people); err != nil {
			return err
		}
	}
	live := map[string]bool{}
	var cols, declarations []*catalogv1.PlexCollection
	for i := range list.Items {
		pc := &list.Items[i]
		if pc.Spec.Recommended == nil || pc.DeletionTimestamp != nil {
			continue
		}
		if forEveryone(pc) {
			// A declaration for each person holds no titles and is asked
			// for none: an answer under its name is forgotten below.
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
		if err := c.Keep(ctx, pc, people); err != nil {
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
	people, err := c.peopleNow(ctx)
	if err != nil {
		return nil, err
	}
	var out []recommend.Declared
	for i := range list.Items {
		pc := &list.Items[i]
		if pc.Spec.Recommended == nil || pc.DeletionTimestamp != nil || forEveryone(pc) {
			continue
		}
		out = append(out, declaredOf(pc, people))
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

// peopleNow is every person the signals know, read at most every peopleTTL.
func (c *Collections) peopleNow(ctx context.Context) ([]signals.Record, error) {
	now := c.now()
	c.mu.Lock()
	if c.people != nil && now.Sub(c.peopleAt) < peopleTTL {
		p := c.people
		c.mu.Unlock()
		return p, nil
	}
	c.mu.Unlock()
	recs, err := signals.All(ctx, c.Signals)
	if err != nil {
		return nil, err
	}
	out := make([]signals.Record, len(recs))
	for i, r := range recs {
		// Who a person is and what their share lets them play, not what
		// they watched: the entries are read again for each keeping.
		out[i] = signals.Record{Account: r.Account, Local: r.Local, Username: r.Username, Owner: r.Owner, Home: r.Home, Managed: r.Managed, Access: r.Access}
	}
	c.mu.Lock()
	c.people, c.peopleAt = out, now
	c.mu.Unlock()
	return out, nil
}

// Keep applies pc's picks as its members, less what its people have
// touched, and keeps its rows.
func (c *Collections) Keep(ctx context.Context, pc *catalogv1.PlexCollection, people []signals.Record) error {
	uid := string(pc.UID)
	picks, err := c.picks(ctx, uid)
	if err != nil {
		return err
	}
	var chosen []recommend.Pick
	if picks != nil {
		touched, err := c.touchedBy(ctx, accountsOf(pc, people))
		if err != nil {
			return err
		}
		for _, p := range picks.Picks {
			if !touched[recommend.TitleID(p.Kind, p.TmdbID)] {
				chosen = append(chosen, p)
			}
		}
	}
	certs, err := c.apply(ctx, pc, chosen)
	if err != nil {
		return err
	}
	allow := allowed(pc, people)
	return c.children(ctx, pc, picks, nameOf(picks, people), allow, contentRatingOf(allow, certs))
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

// touchedBy are the titles any of accounts has played, marked or rated:
// the shelf shows none of them.
func (c *Collections) touchedBy(ctx context.Context, accounts []int64) (map[string]bool, error) {
	out := map[string]bool{}
	for _, a := range accounts {
		rec, ok, err := signals.Read(ctx, c.Signals, a)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, e := range rec.Entries {
			if e.Touched() {
				out[e.ID] = true
			}
		}
	}
	return out, nil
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
	var have []string
	if m := pc.Spec.Members; m != nil {
		for _, it := range m.Items {
			have = append(have, it.Name)
		}
	}
	if slices.Equal(names, have) {
		return certs, nil
	}
	spec := catalogac.PlexCollectionSpec()
	if len(names) > 0 {
		items := make([]*catalogac.PlexMemberApplyConfiguration, len(names))
		for i, n := range names {
			items[i] = catalogac.PlexMember().WithKind(member).WithName(n)
		}
		spec.WithMembers(catalogac.PlexMembers().WithItems(items...))
	}
	if _, err := k8s.Apply(ctx, c.Client, k8s.ManagerCatalogRecommend, catalogac.PlexCollection(pc.Name, pc.Namespace).WithSpec(spec)); err != nil {
		return nil, fmt.Errorf("recommend: the members of %s: %w", pc.Name, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: collection members kept", "collection", pc.Name, "members", len(names))
	return certs, nil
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

// forget deletes the picks of collections that are no longer live.
func (c *Collections) forget(ctx context.Context, live map[string]bool) error {
	keys, err := c.Picks.Keys(ctx)
	if err != nil {
		return fmt.Errorf("recommend: the picks: %w", err)
	}
	for _, k := range keys {
		if live[k] {
			continue
		}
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
