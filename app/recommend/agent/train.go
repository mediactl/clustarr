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

package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"runtime"
	"slices"
	"time"

	"github.com/jonboulle/clockwork"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/ease"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead/solve"
	"github.com/mediactl/clustarr/pkg/recommend/linear/walk"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/version"
)

// The outcomes of a training, the metric's label.
const (
	TrainDone    = "done"
	TrainRefused = "refused"
	trainFailed  = "failed"
)

// leadTitles is how many of the best-liked films a library lacks its leads
// file holds (the recommendation engine, phase 4, section 1: L = 1,000).
const leadTitles = 1000

// likeStars is a like, in half stars (measure.DefaultLike).
const likeStars = uint8(2 * measure.DefaultLike)

// Trainer makes a library's model (ADR-0034, design section 6.2): the handler
// of schema.RecommendTrainTask. It reads the catalog, the signals and the
// ratings object and writes "linear.<library>".
type Trainer struct {
	// Catalog is clustarr-recommend-catalog and Signals
	// clustarr-recommend-signals.
	Catalog, Signals events.KV
	// Store is events.BucketRecommendModels.
	Store events.ObjectStore
	Clock clockwork.Clock
	// Embed asks the embeddings endpoint for the cards encoder's vectors, and
	// EmbedModel is the model it asks for; nil and "" with no endpoint set.
	Embed      Embedder
	EmbedModel string
}

// training is one library's, in the order of its steps.
type training struct {
	task    schema.RecommendTrainTask
	params  train.Params
	catalog []recommend.Title
	// ids are the model's titles, ascending, and at each one's position.
	ids []int32
	at  map[int32]int32
	// library are the titles on the server in the library, by position.
	library []recommend.Title
	ratings ratings.Header
	version string // the ratings object's digest
}

// Train trains task's library. It answers TrainDone with the model written,
// TrainRefused with the model that stood untouched, or an error.
func (t *Trainer) Train(ctx context.Context, task schema.RecommendTrainTask) (outcome string, err error) {
	ctx, span := tracing.Start(ctx, "recommend.agent.Train")
	defer func() {
		if err != nil {
			outcome = trainFailed
			tracing.RecordError(span, err)
		}
		metrics.RecommendTrainsTotal.WithLabelValues(outcome).Inc()
		span.End()
	}()
	log := logging.FromContext(ctx).With("library", task.Library)
	tr := &training{task: task, params: train.Defaults()}
	started := time.Now()

	if err := stage(ctx, "catalog", func(ctx context.Context) error { return t.universe(ctx, tr) }); err != nil {
		return "", err
	}
	n := len(tr.ids)
	likes := make([]uint32, n)
	var tables []*linear.Table
	var held []measure.Person
	var popular []uint32 // training likes, under the floor too
	if task.Dataset != "" {
		var walkTable, easeTable *linear.Table
		if err := stage(ctx, "walk", func(ctx context.Context) error {
			var cooc *gram.Weighted
			var err error
			if err = t.trainingPeople(ctx, tr, nil, func(people peopleSeq) error {
				cooc, err = gram.Walk(n, tr.params.Alpha, people)
				return err
			}); err != nil {
				return err
			}
			walkTable, err = linear.NewTable(linear.Walk, tr.params.WalkK, walk.Rows(cooc, tr.params.Beta, tr.params.WalkK, tr.params.MinLikes))
			return err
		}); err != nil {
			return "", err
		}
		if err := stage(ctx, "ease", func(ctx context.Context) error {
			var m *gram.Matrix
			var err error
			if err = t.trainingPeople(ctx, tr, &held, func(people peopleSeq) error {
				m, err = gram.Count(n, people)
				return err
			}); err != nil {
				return err
			}
			popular = slices.Clone(m.Likes)
			rows, err := ease.Rows(m, tr.params.Lambda, tr.params.EaseK, tr.params.MinLikes)
			if err != nil {
				return err
			}
			easeTable, err = linear.NewTable(linear.EASE, tr.params.EaseK, rows)
			return err
		}); err != nil {
			return "", err
		}
		likes = linear.Floor(popular, tr.params.MinLikes)
		tables = append(tables, easeTable, walkTable)
	}
	var encoder string // what made the content table
	if err := stage(ctx, "content", func(ctx context.Context) error {
		e, err := t.encoder(ctx, tr)
		if err != nil {
			return err
		}
		encoder = e.Name()
		c, err := content.Table(ctx, n, e, tr.params.ContentK)
		tables = append(tables, c)
		return err
	}); err != nil {
		return "", err
	}
	built := t.Clock.Now().UTC().Truncate(time.Millisecond)
	model, err := linear.New(built, tr.ids, likes, tables...)
	if err != nil {
		return "", fmt.Errorf("recommend: the model: %w", err)
	}

	var quality train.Quality
	var judged bool
	var people int
	if task.Dataset != "" {
		if err := stage(ctx, "measure", func(ctx context.Context) error {
			quality, err = judge(ctx, model, tr, popular, held)
			return err
		}); err != nil {
			return "", err
		}
		for name, folds := range quality {
			for fold, c := range folds {
				metrics.RecommendModelQuality.WithLabelValues(name, fold, "ndcg").Set(float64(c.NDCG) / 1e4)
				metrics.RecommendModelQuality.WithLabelValues(name, fold, "recall").Set(float64(c.Recall) / 1e4)
			}
		}
		// Section 6.2 step 6. Too few measured people judge nothing: the
		// model is published, and says it was not judged.
		join, base := quality[modelJoin][foldFive], quality[modelPopularity][foldFive]
		people = join.People
		judged = people >= tr.params.JudgePeople
		if judged && join.NDCG <= base.NDCG {
			log.WarnContext(ctx, "recommend: the model is refused and the one that stood stays: its join is not above popularity",
				"joinNDCG", float64(join.NDCG)/1e4, "popularityNDCG", float64(base.NDCG)/1e4, "people", people)
			return TrainRefused, nil
		}
	}

	var lastDay time.Time
	if task.Dataset != "" && tr.ratings.LastDay != 0 {
		lastDay = tr.ratings.Last()
	}
	if err := stage(ctx, "write", func(ctx context.Context) error {
		var b bytes.Buffer
		if err := model.Write(&b); err != nil {
			return err
		}
		meta := train.Meta{
			Library: task.Library, Kind: string(task.Kind), Built: built,
			Dataset: task.Dataset, DatasetVersion: tr.version,
			Universe: train.UniverseDigest(tr.ids), Titles: n,
			Params:  tr.params.Digest(train.ParamsEncoder(task.Encoder, t.EmbedModel)),
			Encoder: encoder,
			Quality: quality,
			Judged:  judged, People: people, LastDay: lastDay,
		}
		_, err := t.Store.Put(ctx, train.ModelObject(task.Library), bytes.NewReader(b.Bytes()),
			events.ObjectMeta{Metadata: meta.Metadata("agent-recommend@" + version.String())})
		return err
	}); err != nil {
		return "", err
	}
	metrics.RecommendModelTitles.WithLabelValues(string(task.Kind)).Set(float64(n))
	log.InfoContext(ctx, "recommend: a model was published", "titles", n, "dataset", task.Dataset, "judged", judged, "people", people,
		"took", time.Since(started).Round(time.Millisecond).String())

	// The model stands whatever becomes of its leads. The leads file of the
	// build before goes first, so that a step that fails or is killed leaves
	// none rather than one of another build.
	lerr := t.Store.Delete(ctx, train.LeadsObject(task.Library))
	if errors.Is(lerr, events.ErrObjectNotFound) {
		lerr = nil
	}
	// Films alone have a dataset (design section 6.2).
	if task.Dataset != "" && task.Kind == recommend.KindMovie {
		if lerr == nil {
			// The first solve's people and counts are let go of before the
			// second is made: its matrix is the task's memory.
			held, popular = nil, nil
			runtime.GC()
			lerr = stage(ctx, "leads", func(ctx context.Context) error { return t.writeLeads(ctx, tr, model) })
		}
		if lerr != nil && ctx.Err() == nil {
			metrics.RecommendLeadFailuresTotal.WithLabelValues(string(task.Kind)).Inc()
		}
	}
	// A training cut off in the leads step is not acknowledged: it is
	// delivered again and trains from the start.
	if cut := ctx.Err(); cut != nil {
		return "", fmt.Errorf("recommend: train, leads: %w", cut)
	}
	if lerr != nil {
		log.WarnContext(ctx, "recommend: the model is published and its leads are not", "err", lerr)
	}
	return TrainDone, nil
}

// writeLeads makes the leads file of the model just published: the best-liked
// films of the dataset the catalog does not hold, and what the library's
// titles give to each (the second solve). A film the catalog holds with no
// file is a row waiting for its file, not a lead.
func (t *Trainer) writeLeads(ctx context.Context, tr *training, model *linear.Model) error {
	have := map[int32]bool{}
	for _, title := range tr.catalog {
		if title.Kind == tr.task.Kind && title.TmdbID > 0 && title.TmdbID <= math.MaxInt32 {
			have[int32(title.TmdbID)] = true
		}
	}
	for _, id := range tr.ids {
		have[id] = true
	}
	tr.catalog, tr.library = nil, nil
	ids, err := t.leads(ctx, tr, have, leadTitles)
	if err != nil {
		return err
	}
	u := solve.NewUniverse(model, ids)
	var leads *lead.Leads
	if len(ids) == 0 {
		// Nothing is lacked: an empty file says so, and nothing is due.
		leads, err = lead.New(model, nil, nil)
	} else {
		second := &training{task: tr.task, params: tr.params, version: tr.version, at: make(map[int32]int32, u.Len())}
		for _, own := range [][]int32{tr.ids, ids} {
			for _, id := range own {
				second.at[id], _ = u.Position(id)
			}
		}
		p := tr.params
		leads, err = solve.Build(u,
			solve.Params{Lambda: p.Lambda, EaseK: p.EaseK, Alpha: p.Alpha, Beta: p.Beta, WalkK: p.WalkK, MinLikes: p.MinLikes},
			func(count func(iter.Seq[[]int32]) error) error {
				return t.trainingPeople(ctx, second, nil, func(people peopleSeq) error { return count(iter.Seq[[]int32](people)) })
			})
	}
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := leads.Write(&b); err != nil {
		return err
	}
	meta := train.LeadsMetadata(tr.task.Library, model.Built(), "agent-recommend@"+version.String())
	if _, err := t.Store.Put(ctx, train.LeadsObject(tr.task.Library), bytes.NewReader(b.Bytes()),
		events.ObjectMeta{Metadata: meta}); err != nil {
		return fmt.Errorf("the leads object: %w", err)
	}
	metrics.RecommendLeads.WithLabelValues(string(tr.task.Kind)).Set(float64(leads.Len()))
	logging.FromContext(ctx).InfoContext(ctx, "recommend: a leads file was published", "library", tr.task.Library, "leads", leads.Len())
	return nil
}

// stage runs one step of a training under its span and histogram.
func stage(ctx context.Context, name string, run func(context.Context) error) error {
	ctx, span := tracing.Start(ctx, "recommend.train."+name)
	defer span.End()
	started := time.Now()
	err := run(ctx)
	metrics.RecommendTrainSeconds.WithLabelValues(name).Observe(time.Since(started).Seconds())
	if err != nil {
		tracing.RecordError(span, err)
		return fmt.Errorf("recommend: train, %s: %w", name, err)
	}
	return nil
}

// universe reads the catalog and says which titles the model holds (section
// 6.2): the library's, any of the kind in anyone's signals and, with a
// dataset and Params.Leads, the best-liked titles the server lacks.
func (t *Trainer) universe(ctx context.Context, tr *training) error {
	entries, err := t.Catalog.Entries(ctx)
	if err != nil {
		return fmt.Errorf("the catalog: %w", err)
	}
	var library []recommend.Title
	onServer := map[int32]bool{}
	for _, e := range entries {
		var title recommend.Title
		if err := json.Unmarshal(e.Value, &title); err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "recommend: an undecodable catalog entry", "key", e.Key, "err", err)
			continue
		}
		tr.catalog = append(tr.catalog, title)
		if title.Kind != tr.task.Kind || !title.OnServer || title.TmdbID <= 0 || title.TmdbID > math.MaxInt32 {
			continue
		}
		onServer[int32(title.TmdbID)] = true
		if title.Section == tr.task.Library {
			library = append(library, title)
		}
	}
	if len(library) == 0 {
		return fmt.Errorf("the catalog holds no title of library %q", tr.task.Library)
	}
	// Past the cap, the least voted are left out.
	slices.SortFunc(library, func(a, b recommend.Title) int {
		return cmp.Or(cmp.Compare(b.Votes, a.Votes), cmp.Compare(a.TmdbID, b.TmdbID))
	})
	set := map[int32]bool{}
	add := func(id int32) {
		if len(set) < tr.params.Universe {
			set[id] = true
		}
	}
	for _, title := range library {
		add(int32(title.TmdbID))
	}
	people, err := signals.All(ctx, t.Signals)
	if err != nil {
		return err
	}
	var touched []int32
	for _, p := range people {
		for _, e := range p.Entries {
			if e.Kind == tr.task.Kind && e.TmdbID > 0 && e.TmdbID <= math.MaxInt32 {
				touched = append(touched, int32(e.TmdbID))
			}
		}
	}
	slices.Sort(touched)
	for _, id := range touched {
		add(id)
	}
	if tr.task.Dataset != "" && tr.params.Leads > 0 {
		leads, err := t.leads(ctx, tr, onServer, tr.params.Leads)
		if err != nil {
			return err
		}
		for _, id := range leads {
			add(id)
		}
	}
	tr.ids = make([]int32, 0, len(set))
	for id := range set {
		tr.ids = append(tr.ids, id)
	}
	slices.Sort(tr.ids)
	tr.at = make(map[int32]int32, len(tr.ids))
	for p, id := range tr.ids {
		tr.at[id] = int32(p)
	}
	tr.library = slices.DeleteFunc(library, func(title recommend.Title) bool {
		_, ok := tr.at[int32(title.TmdbID)]
		return !ok
	})
	return nil
}

// leads are the best-liked titles of the dataset that are not in have, most
// liked first, at most limit.
func (t *Trainer) leads(ctx context.Context, tr *training, have map[int32]bool, limit int) ([]int32, error) {
	counts := map[int32]uint32{}
	err := t.eachPerson(ctx, tr, func(_ int64, list []ratings.Rating) error {
		for _, r := range list {
			if r.Stars >= likeStars && !have[r.TMDB] {
				counts[r.TMDB]++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]int32, 0, len(counts))
	for id, c := range counts {
		if c >= tr.params.MinLikes {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b int32) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b)) })
	return out[:min(len(out), limit)], nil
}

// eachPerson is one pass over the ratings object, opened again each time: a
// Reader allows one. The rest of the object is drained after it, where the
// store checks its digest.
func (t *Trainer) eachPerson(ctx context.Context, tr *training, fn func(int64, []ratings.Rating) error) error {
	info, body, err := t.Store.Get(ctx, train.RatingsObject(tr.task.Dataset))
	if err != nil {
		return fmt.Errorf("the ratings object: %w", err)
	}
	defer func() { _ = body.Close() }()
	if tr.version != "" && tr.version != info.Digest {
		return errors.New("the ratings object changed during the training")
	}
	tr.version = info.Digest
	r, err := ratings.NewReader(body, 0)
	if err != nil {
		return err
	}
	if r.Header().Dataset != tr.task.Dataset {
		return fmt.Errorf("the ratings object holds %q", r.Header().Dataset)
	}
	tr.ratings = r.Header()
	var n int
	if err := r.Each(func(person int64, list []ratings.Rating) error {
		if n++; n%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		return fn(person, list)
	}); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return fmt.Errorf("the ratings object: %w", err)
	}
	return nil
}

// peopleSeq is what gram counts: each person's liked positions.
type peopleSeq = func(yield func([]int32) bool)

var errStopped = errors.New("recommend: the count stopped")

// trainingPeople hands count the public people who are trained on. With held
// not nil it also keeps those held out, their likes of the model's titles
// alone: nobody else is kept.
func (t *Trainer) trainingPeople(ctx context.Context, tr *training, held *[]measure.Person, count func(peopleSeq) error) error {
	var read error
	err := count(func(yield func([]int32) bool) {
		var liked []int32
		read = t.eachPerson(ctx, tr, func(person int64, list []ratings.Rating) error {
			out := held != nil && person%int64(tr.params.HoldOut) == 0
			if person%int64(tr.params.HoldOut) == 0 && !out {
				return nil
			}
			liked = liked[:0]
			var events []measure.Event
			for _, r := range list {
				if r.Stars < likeStars {
					continue
				}
				i, ok := tr.at[r.TMDB]
				if !ok {
					continue
				}
				if out {
					// The day, then the order rated in.
					events = append(events, measure.Event{
						Item: i, Rating: float64(r.Stars) / 2,
						Time: int64(r.Day)<<32 | int64(len(events)),
					})
					continue
				}
				liked = append(liked, i)
			}
			if out {
				if len(events) > 0 {
					*held = append(*held, measure.Person{ID: person, Likes: events})
				}
				return nil
			}
			if len(liked) > 0 && !yield(liked) {
				return errStopped
			}
			return nil
		})
	})
	if read != nil && !errors.Is(read, errStopped) {
		return read
	}
	return err
}

// handle is Trainer's side of the consumer.
func (t *Trainer) handle(ctx context.Context, task schema.RecommendTrainTask) error {
	if task.Library == "" || (task.Kind != recommend.KindMovie && task.Kind != recommend.KindSeries) {
		return events.Discard("a training of no library", fmt.Errorf("library %q kind %q", task.Library, task.Kind))
	}
	_, err := t.Train(ctx, task)
	return err
}
