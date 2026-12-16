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
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/collection"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/version"
)

const (
	// keepEvery is how often the keeper looks at the recommended
	// collections: a new one, or a changed spec, is asked within it.
	keepEvery = 2 * time.Minute
	// askAgainAfter is how long the keeper waits for the recommend agent
	// before it asks the same question again.
	askAgainAfter = time.Hour
)

// Collections keeps every recommended PlexCollection (spec.recommended,
// the recommendations design, 2026-12-16, §14): it asks the recommend agent
// to choose its members whenever what the model would be shown changes,
// and applies the agent's answer as the collection's spec.members under its
// own field manager. A collection's question is its people's merged
// history: the candidates in the collection's own Plex section, of its item
// type, that they have not watched.
type Collections struct {
	// Client lists and applies PlexCollections, and reads Movies and
	// Series by the data service's lookup.External index.
	Client    client.Client
	Namespace string
	// History is clustarr-recommend-history; Picks is clustarr-recommend.
	History events.KV
	Picks   events.KV
	Bus     events.Publisher
	// Placer finds the Plex section of each title.
	Placer *collection.Placer
	Clock  func() time.Time

	mu sync.Mutex
	// asked is each collection's last question, by UID: its inputs and
	// when it was asked.
	asked map[string]asked
	// kept is each collection's last keeping, by UID: what it was kept
	// from (keptKey) and when. A collection none of that changed for is
	// not looked at again within askAgainAfter, so a tick costs a read of
	// each one's picks rather than a library lookup of every candidate.
	kept map[string]asked
}

type asked struct {
	inputs string
	at     time.Time
}

// Run keeps the collections every keepEvery until ctx ends.
func (c *Collections) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	t := time.NewTicker(keepEvery)
	defer t.Stop()
	for {
		if err := c.Once(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: the recommended collections were not kept", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Once keeps every recommended collection once, and forgets the picks of
// collections that are gone.
func (c *Collections) Once(ctx context.Context) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.collections.Once")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	var list catalogv1.PlexCollectionList
	if err := c.Client.List(ctx, &list, client.InNamespace(c.Namespace)); err != nil {
		return fmt.Errorf("recommend: PlexCollections: %w", err)
	}
	live := map[string]bool{}
	var cols []*catalogv1.PlexCollection
	for i := range list.Items {
		if pc := &list.Items[i]; pc.Spec.Recommended != nil && pc.DeletionTimestamp == nil {
			cols = append(cols, pc)
			live[string(pc.UID)] = true
		}
	}
	if err := c.forget(ctx, live); err != nil {
		return err
	}
	if len(cols) == 0 {
		return nil
	}
	hs, err := recommend.Histories(ctx, c.History)
	if err != nil {
		return err
	}
	var errs []error
	for _, pc := range cols {
		if err := c.Keep(ctx, pc, hs); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", pc.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Keep asks pc's question when its answer no longer stands, and applies
// the answer there is as pc's members.
func (c *Collections) Keep(ctx context.Context, pc *catalogv1.PlexCollection, hs []recommend.History) error {
	now := c.now()
	r := pc.Spec.Recommended
	uid := string(pc.UID)
	picks, err := c.picks(ctx, uid)
	if err != nil {
		return err
	}
	key := keptKey(pc, recommend.Of(hs, r.Users), picks)
	c.mu.Lock()
	last, ok := c.kept[uid]
	c.mu.Unlock()
	if ok && last.inputs == key && now.Sub(last.at) < askAgainAfter {
		return nil
	}
	ask, err := c.ask(ctx, pc, hs)
	if err != nil {
		return err
	}
	inputs := recommend.Digest(ask, r.URL, r.Model)
	if len(ask.Candidates) > 0 && (picks == nil || !recommend.Stands(picks.Model, picks.Inputs, picks.BuiltAt, inputs, now)) {
		if err := c.publish(ctx, now, pc, ask, inputs); err != nil {
			return err
		}
	}
	var chosen []recommend.Pick
	if picks != nil && len(ask.Candidates) > 0 {
		chosen = picks.Picks
	}
	if err := c.apply(ctx, pc, chosen); err != nil {
		return err
	}
	c.mu.Lock()
	if c.kept == nil {
		c.kept = map[string]asked{}
	}
	c.kept[uid] = asked{inputs: key, at: now}
	c.mu.Unlock()
	return nil
}

// keptKey is what pc's keeping is made from: pc as it stands (its
// resourceVersion, which its own members' apply moves too), when each of
// its people's histories was written, and when its answer was.
func keptKey(pc *catalogv1.PlexCollection, hs []recommend.History, picks *recommend.Picks) string {
	var b strings.Builder
	b.WriteString(pc.ResourceVersion)
	for _, h := range hs {
		fmt.Fprintf(&b, "|%d@%d", h.Account, h.BuiltAt.UnixNano())
	}
	if picks != nil {
		fmt.Fprintf(&b, "|picks@%d", picks.BuiltAt.UnixNano())
	}
	return b.String()
}

// ask is pc's question: its people's merged history, and of their
// candidates those of its item type in its library.
func (c *Collections) ask(ctx context.Context, pc *catalogv1.PlexCollection, hs []recommend.History) (recommend.Ask, error) {
	r := pc.Spec.Recommended
	kind := recommend.KindMovie
	if pc.Spec.ItemType == catalogv1.PlexItemShow {
		kind = recommend.KindSeries
	}
	recent, cands := recommend.Merge(recommend.Of(hs, r.Users))
	ask := recommend.AskOf(kind, true, false, r.Prompt, recent, cands, int(r.Limit))
	in := ask.Candidates[:0:0]
	for _, cand := range ask.Candidates {
		obj, err := c.find(ctx, cand.Kind, cand.TmdbID)
		if err != nil {
			return ask, err
		}
		if obj == nil {
			continue
		}
		at, err := c.Placer.Place(ctx, obj)
		if err != nil {
			return ask, fmt.Errorf("recommend: %w", err)
		}
		if at.Section == pc.Spec.Library {
			in = append(in, cand)
		}
	}
	ask.Candidates = in
	return ask, nil
}

// apply declares chosen, those of them the library still holds, as pc's
// members; none releases them.
func (c *Collections) apply(ctx context.Context, pc *catalogv1.PlexCollection, chosen []recommend.Pick) error {
	limit := int(pc.Spec.Recommended.Limit)
	if limit <= 0 {
		limit = recommend.MaxLimit
	}
	member := "Movie"
	if pc.Spec.ItemType == catalogv1.PlexItemShow {
		member = "Series"
	}
	var names []string
	for _, p := range chosen {
		if len(names) == limit {
			break
		}
		obj, err := c.find(ctx, p.Kind, p.TmdbID)
		if err != nil {
			return err
		}
		if obj != nil && !slices.Contains(names, obj.GetName()) {
			names = append(names, obj.GetName())
		}
	}
	var have []string
	if m := pc.Spec.Members; m != nil {
		for _, it := range m.Items {
			have = append(have, it.Name)
		}
	}
	if slices.Equal(names, have) {
		return nil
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
		return fmt.Errorf("recommend: the members of %s: %w", pc.Name, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: collection members kept", "collection", pc.Name, "members", len(names))
	return nil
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
		return nil, nil //nolint:nilerr // an unreadable answer is asked again
	}
	return &p, nil
}

// publish hands pc's question to the recommend agent, once per inputs
// within askAgainAfter. The Msg-Id names the inputs, so a second keeper
// inside the work stream's duplicate window is a duplicate.
func (c *Collections) publish(ctx context.Context, now time.Time, pc *catalogv1.PlexCollection, ask recommend.Ask, inputs string) error {
	uid := string(pc.UID)
	c.mu.Lock()
	last, ok := c.asked[uid]
	c.mu.Unlock()
	if ok && last.inputs == inputs && now.Sub(last.at) < askAgainAfter {
		return nil
	}
	r := pc.Spec.Recommended
	task := recommend.Task{
		Collection: uid, Namespace: pc.Namespace, Name: pc.Name,
		URL: r.URL, Model: r.Model, Ask: ask, Inputs: inputs,
	}
	name, data, err := schema.Encode(schema.RecommendTask{Task: task})
	if err != nil {
		return err
	}
	id := "recommend:" + uid + ":" + inputs[:16]
	env := &events.Envelope{
		ID: id, Type: "catalog.RecommendTask", Schema: name,
		Source: "catalog@" + version.String(), Key: uid, Time: now, Data: data,
	}
	if _, err := c.Bus.Publish(ctx, events.WorkRecommendSubject(uid), env, events.WithMsgID(id)); err != nil {
		return fmt.Errorf("recommend: publish the question of %s: %w", pc.Name, err)
	}
	c.mu.Lock()
	if c.asked == nil {
		c.asked = map[string]asked{}
	}
	c.asked[uid] = asked{inputs: inputs, at: now}
	c.mu.Unlock()
	metrics.RecommendTasksTotal.WithLabelValues().Inc()
	logging.FromContext(ctx).InfoContext(ctx, "recommend: collection question published", "collection", pc.Name,
		"watched", len(ask.Recent), "candidates", len(ask.Candidates))
	return nil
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
		c.mu.Lock()
		delete(c.asked, k)
		delete(c.kept, k)
		c.mu.Unlock()
	}
	return nil
}

func (c *Collections) now() time.Time {
	if c.Clock != nil {
		return c.Clock()
	}
	return time.Now()
}
