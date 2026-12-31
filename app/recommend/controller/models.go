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
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/version"
)

// When a library's model and the ratings are due (the recommendation engine
// design, ADR-0034, sections 6.2 and 6.5).
const (
	// modelsEvery is how often Run looks, unless Models.Every says.
	modelsEvery = 5 * time.Minute
	// modelFloor is the least time between two trainings of one library,
	// unless Models.Floor says.
	modelFloor = 24 * time.Hour
	// modelAge is how old a model may grow.
	modelAge = 7 * 24 * time.Hour
	// ratingsFloor is the least time between two requests for the ratings,
	// and ratingsWait how long the first is waited for before a library that
	// has no model is given one of content alone.
	ratingsFloor = 6 * time.Hour
	ratingsWait  = time.Hour
	// The manager's records, in the signals bucket; not all digits, so
	// signals.All skips them.
	modelKeyPrefix   = dueKeyPrefix + "model."
	ratingsKeyPrefix = dueKeyPrefix + "ratings."
)

// LibraryTitles is one Plex library and the TMDB ids of its titles on the
// server, ascending.
type LibraryTitles struct {
	Library string
	Kind    recommend.Kind
	IDs     []int32
}

// Libraries is what the last complete pass found in each library; false
// before there is one (Indexed).
func (c *Catalog) Libraries() ([]LibraryTitles, bool) {
	idx := c.index.Load()
	if idx == nil {
		return nil, false
	}
	type key struct {
		library string
		kind    recommend.Kind
	}
	ids := map[key][]int32{}
	for id, t := range idx.titles {
		kind, tmdb, ok := recommend.ParseTitleID(id)
		if !ok || t.section == "" || tmdb > math.MaxInt32 {
			continue
		}
		k := key{t.section, kind}
		ids[k] = append(ids[k], int32(tmdb))
	}
	out := make([]LibraryTitles, 0, len(ids))
	for k, v := range ids {
		slices.Sort(v)
		out = append(out, LibraryTitles{Library: k.library, Kind: k.kind, IDs: v})
	}
	// A section holds one kind; two of one name are one model object, so the
	// larger is trained.
	slices.SortFunc(out, func(a, b LibraryTitles) int {
		if a.Library != b.Library {
			if a.Library < b.Library {
				return -1
			}
			return 1
		}
		return len(b.IDs) - len(a.IDs)
	})
	return slices.CompactFunc(out, func(a, b LibraryTitles) bool { return a.Library == b.Library }), true
}

// Stamps says, for each library, what a person's list and wants are made from
// that can change under them: the model's version, its leads file's where it
// has one, and the titles the library holds
// (the recommendation engine design, section 6.5). The due pass settles a
// person again when a stamp of theirs differs from the one it last settled
// them at. There is none before the catalog is through the library.
func (m *Models) Stamps(ctx context.Context) (map[string]string, error) {
	libraries, ok := m.Libraries()
	if !ok {
		return nil, nil
	}
	out := make(map[string]string, len(libraries))
	for _, l := range libraries {
		built := ""
		info, err := m.Store.Info(ctx, train.ModelObject(l.Library))
		switch {
		case err == nil:
			built = strconv.FormatInt(train.ParseMeta(info.Metadata).Built.UnixMilli(), 10)
		case !errors.Is(err, events.ErrObjectNotFound):
			return nil, fmt.Errorf("recommend: the model of %s: %w", l.Library, err)
		}
		out[l.Library] = built + "/" + train.UniverseDigest(l.IDs)
		// The leads are written after their model, so their arrival is a
		// change of its own. Only a training writes them, never a settle.
		leads, err := m.Store.Info(ctx, train.LeadsObject(l.Library))
		switch {
		case err == nil:
			out[l.Library] += "/" + strconv.FormatInt(train.ParseMeta(leads.Metadata).Built.UnixMilli(), 10)
		case !errors.Is(err, events.ErrObjectNotFound):
			return nil, fmt.Errorf("recommend: the leads of %s: %w", l.Library, err)
		}
	}
	return out, nil
}

// Models decides when each library's model is trained and when the ratings
// are fetched, and publishes the work for the recommend agent. It is the
// leader's, one pass at a time, and what it asked lives in the signals bucket
// so a manager restart asks nothing twice.
type Models struct {
	Bus events.Publisher
	// Signals is clustarr-recommend-signals, which holds the records.
	Signals events.KV
	// Store is events.BucketRecommendModels, read alone.
	Store events.ObjectStore
	// Libraries is Catalog.Libraries.
	Libraries func() ([]LibraryTitles, bool)
	// Dataset is the ratings dataset film libraries train from when its
	// object is in the store, "" for none.
	Dataset string
	// Fetch is the operator's switch: the agent is asked to fetch Dataset.
	// Without it an object put by hand is used and nothing is asked for.
	Fetch bool
	// Every is how often Run looks and Floor the least time between two
	// trainings of one library; 5 minutes and 24 hours when zero.
	Every, Floor time.Duration
	// Encoder is the configured content encoder (train.Encoder): auto, facts
	// or cards, "" as auto. EmbedModel is the embeddings endpoint's model, ""
	// with no endpoint. What a library gets is train.EncoderFor's.
	Encoder, EmbedModel string
	Clock               func() time.Time
}

// modelRecord is what was last asked of a library.
type modelRecord struct {
	Library string    `json:"library"`
	AskedAt time.Time `json:"askedAt,omitzero"`
	// IDs are the library's titles then.
	IDs []int32 `json:"ids,omitempty"`
}

type ratingsRecord struct {
	// FirstAsked is the first request since the object last stood.
	FirstAsked time.Time `json:"firstAsked,omitzero"`
	AskedAt    time.Time `json:"askedAt,omitzero"`
}

// Run looks every Every until ctx ends.
func (m *Models) Run(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "recommend.controller")
	t := time.NewTicker(cmp.Or(m.Every, modelsEvery))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if err := m.Once(ctx); err != nil && ctx.Err() == nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: due models were not all asked for", "err", err)
		}
	}
}

// standing is the ratings object as a pass found it.
type standing struct {
	dataset, version string
	// waiting says fetching is on, the object is not there yet and it has
	// not been waited for long.
	waiting bool
	// missing says the dataset is on and the object is not there.
	missing bool
}

// Once asks for the ratings if they are due, then for each library whose
// model is.
func (m *Models) Once(ctx context.Context) (err error) {
	ctx, span := tracing.Start(ctx, "recommend.models.Once")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	libraries, ok := m.Libraries()
	if !ok {
		return nil
	}
	have, err := m.ratings(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range libraries {
		if err := m.library(ctx, l, have); err != nil {
			errs = append(errs, fmt.Errorf("library %s: %w", l.Library, err))
		}
	}
	return errors.Join(errs...)
}

// ratings reads the object and, with Fetch, publishes the ratings task when it is missing or is another
// archive's.
func (m *Models) ratings(ctx context.Context) (standing, error) {
	if m.Dataset == "" {
		return standing{}, nil
	}
	ds, ok := ratings.Lookup(m.Dataset)
	if !ok {
		return standing{}, fmt.Errorf("recommend: unknown ratings dataset %q", m.Dataset)
	}
	out := standing{dataset: ds.Name}
	info, err := m.Store.Info(ctx, train.RatingsObject(ds.Name))
	switch {
	case errors.Is(err, events.ErrObjectNotFound):
		out.missing = true
		if !m.Fetch {
			return out, nil
		}
	case err != nil:
		return out, fmt.Errorf("recommend: the ratings object: %w", err)
	default:
		out.version = info.Digest
		// One put by hand carries no archive digest and stands.
		if sum := info.Metadata[train.MetaDatasetVersion]; !m.Fetch || sum == "" || sum == ds.SHA256 {
			return out, nil
		}
	}
	key := ratingsKeyPrefix + ds.Name
	var rec ratingsRecord
	if err := m.read(ctx, key, &rec); err != nil {
		return out, err
	}
	now := m.now()
	if out.missing {
		out.waiting = rec.FirstAsked.IsZero() || now.Sub(rec.FirstAsked) < ratingsWait
	}
	if !rec.AskedAt.IsZero() && now.Sub(rec.AskedAt) < ratingsFloor {
		return out, nil
	}
	id := "recommend-ratings:" + ds.Name + ":" + strconv.FormatInt(now.UnixNano(), 10)
	if err := m.publish(ctx, events.WorkRecommendRatingsSubject(ds.Name), "catalog.RecommendRatingsTask", id,
		schema.RecommendRatingsTask{Dataset: ds.Name}); err != nil {
		return out, err
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: the ratings were asked for", "dataset", ds.Name)
	if rec.FirstAsked.IsZero() || !out.missing {
		rec.FirstAsked = now
	}
	rec.AskedAt = now
	return out, m.write(ctx, key, rec)
}

// library publishes l's training if its model is due.
func (m *Models) library(ctx context.Context, l LibraryTitles, have standing) error {
	// Only films have a dataset (section 6.2).
	dataset, version := "", ""
	if l.Kind == recommend.KindMovie {
		dataset, version = have.dataset, have.version
		if have.missing {
			dataset = ""
		}
	}
	var meta train.Meta
	info, err := m.Store.Info(ctx, train.ModelObject(l.Library))
	exists := err == nil
	switch {
	case exists:
		meta = train.ParseMeta(info.Metadata)
	case !errors.Is(err, events.ErrObjectNotFound):
		return fmt.Errorf("recommend: the model object: %w", err)
	}
	if l.Kind == recommend.KindMovie && have.missing && m.Fetch {
		// A model trained with the ratings is not replaced by one without
		// them because their object is gone; it is fetched again first. A
		// first model waits a while for them.
		if (exists && meta.Dataset != "") || (!exists && have.waiting) {
			return nil
		}
	}
	sum := sha256.Sum256([]byte(l.Library))
	key := modelKeyPrefix + hex.EncodeToString(sum[:8])
	rec := modelRecord{}
	if err := m.read(ctx, key, &rec); err != nil {
		return err
	}
	now := m.now()
	if !rec.AskedAt.IsZero() && now.Sub(rec.AskedAt) < cmp.Or(m.Floor, modelFloor) {
		return nil
	}
	encoder := train.EncoderFor(m.Encoder, l.Kind, m.EmbedModel != "")
	params := train.Defaults().Digest(train.ParamsEncoder(encoder, m.EmbedModel))
	reason := ""
	switch {
	case !exists:
		reason = "no model"
	case meta.Dataset != dataset || meta.DatasetVersion != version:
		reason = "the ratings changed"
	case meta.Params != params:
		reason = "the parameters changed"
	case encoder == train.EncoderCards && m.EmbedModel != "" && meta.Encoder != train.EncoderCards:
		// The agent made the table from facts instead (section 6.3): the
		// floor is what paces the next try. With no endpoint set there is
		// nothing to try.
		reason = "the cards were not made"
	case rec.IDs == nil:
		// The record was lost: what stands is taken as what was asked.
		rec = modelRecord{Library: l.Library, IDs: l.IDs}
		if err := m.write(ctx, key, rec); err != nil {
			return err
		}
	case !slices.Equal(rec.IDs, l.IDs):
		reason = "the library changed"
	}
	// A model trained from the ratings has a leads file of its build. One
	// trained before there were any, or whose leads step failed, is trained
	// again; a library with no dataset has none and is not.
	if reason == "" && exists && dataset != "" && meta.Dataset == dataset {
		leads, err := m.Store.Info(ctx, train.LeadsObject(l.Library))
		switch {
		case errors.Is(err, events.ErrObjectNotFound):
			reason = "no leads"
		case err != nil:
			return fmt.Errorf("recommend: the leads object: %w", err)
		case !train.ParseMeta(leads.Metadata).Built.Equal(meta.Built):
			reason = "the leads are of another model"
		}
	}
	if reason == "" && exists && now.Sub(meta.Built) >= modelAge {
		reason = "a week old"
	}
	if reason == "" {
		return nil
	}
	task := schema.RecommendTrainTask{Library: l.Library, Kind: l.Kind, Dataset: dataset, Encoder: encoder}
	id := "recommend-train:" + hex.EncodeToString(sum[:8]) + ":" + strconv.FormatInt(now.UnixNano(), 10)
	if err := m.publish(ctx, events.WorkRecommendTrainSubject(l.Library), "catalog.RecommendTrainTask", id, task); err != nil {
		return err
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: a training was asked for",
		"library", l.Library, "reason", reason, "titles", len(l.IDs), "dataset", dataset)
	return m.write(ctx, key, modelRecord{Library: l.Library, AskedAt: now, IDs: l.IDs})
}

func (m *Models) publish(ctx context.Context, subject, typ, id string, p schema.Payload) error {
	name, data, err := schema.Encode(p)
	if err != nil {
		return err
	}
	env := &events.Envelope{
		ID: id, Type: typ, Schema: name,
		Source: "catalog@" + version.String(), Key: subject, Time: m.now(), Data: data,
	}
	if _, err := m.Bus.Publish(ctx, subject, env, events.WithMsgID(id)); err != nil {
		return fmt.Errorf("recommend: publish %s: %w", typ, err)
	}
	return nil
}

// read reads key's record into v, which stays zero with none or one that does
// not decode.
func (m *Models) read(ctx context.Context, key string, v any) error {
	e, err := m.Signals.Get(ctx, key)
	if errors.Is(err, events.ErrKeyNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("recommend: the record %s: %w", key, err)
	}
	_ = json.Unmarshal(e.Value, v)
	return nil
}

func (m *Models) write(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := m.Signals.Put(ctx, key, b); err != nil {
		return fmt.Errorf("recommend: write the record %s: %w", key, err)
	}
	return nil
}

func (m *Models) now() time.Time {
	if m.Clock != nil {
		return m.Clock()
	}
	return time.Now()
}
