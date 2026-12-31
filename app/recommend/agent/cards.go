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
	"context"
	"errors"
	"fmt"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend/content"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
	"github.com/mediactl/clustarr/pkg/recommend/content/vectors"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	"github.com/mediactl/clustarr/pkg/version"
)

// The cards encoder of the content table (ADR-0034, design section 6.3).

// maxVectors caps a vectors object read: 5,000 titles of the longest vector
// are 82 MB, and of 768 numbers 8 MB.
const maxVectors = 96 << 20

// embedChunk is how many cards are asked between two writes of the vectors
// object: a pod stopped during a first pass loses no more than this.
const embedChunk = 160

// The outcomes of clustarr_recommend_embeds_total.
const (
	embedDone   = "done"
	embedFailed = "failed"
	embedFacts  = "facts"
)

// Embedder answers a vector for each card's text, nil for one it has none
// for, and with an error those it got before it. It is an *embed.Client.
type Embedder interface {
	Vectors(ctx context.Context, cards []string) ([][]float32, error)
}

// errNoVectors says the cards encoder cannot make this training's table.
var errNoVectors = errors.New("recommend: not every card has a vector")

// encoder is what makes tr's content table: the task's, and facts in place of
// cards when the endpoint fails or any title is left without a vector. Its
// name is what the model records. No log line here says which library or
// title.
func (t *Trainer) encoder(ctx context.Context, tr *training) (content.Encoder, error) {
	if tr.task.Encoder == train.EncoderCards {
		e, err := t.cards(ctx, tr)
		if err == nil {
			return e, nil
		}
		if ctx.Err() != nil || !errors.Is(err, errNoVectors) {
			return nil, err
		}
		metrics.RecommendEmbedsTotal.WithLabelValues(embedFacts).Inc()
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the content table is made from facts, not cards", "err", err)
	}
	return content.NewFacts(tr.task.Kind, tr.ids, tr.catalog), nil
}

// cards embeds the titles whose card is not in the standing vectors object,
// writes the object anew and answers the dense encoder over it. An error that
// is errNoVectors is the endpoint's; any other is the training's.
func (t *Trainer) cards(ctx context.Context, tr *training) (content.Encoder, error) {
	if t.Embed == nil {
		return nil, fmt.Errorf("%w: no embeddings endpoint is set", errNoVectors)
	}
	name := train.CardsName(t.EmbedModel)
	// The model's titles the catalog describes, by position, which is by
	// ascending id.
	at := map[int32]int{}
	for i, id := range tr.ids {
		at[id] = i
	}
	texts := make([]string, len(tr.ids))
	for _, title := range tr.catalog {
		if i, ok := at[int32(title.TmdbID)]; ok && title.Kind == tr.task.Kind && int64(int32(title.TmdbID)) == title.TmdbID {
			texts[i] = card.Text(title, card.First)
		}
	}
	var positions []int
	var digests [][32]byte
	for i, text := range texts {
		if text != "" {
			positions = append(positions, i)
			digests = append(digests, card.Digest(name, text))
		}
	}
	standing, err := t.standing(ctx, tr.task.Library)
	if err != nil {
		return nil, err
	}
	missing, found := vectors.Missing(standing, digests)
	// held is the length of the vectors found, 0 with none.
	held := 0
	for _, v := range found {
		held = len(v)
		break
	}
	// kept is what of found the object holds.
	kept := func() *vectors.Set {
		set := &vectors.Set{Encoder: name}
		for j, i := range positions {
			if v, ok := found[j]; ok {
				set.IDs = append(set.IDs, tr.ids[i])
				set.Digests = append(set.Digests, digests[j])
				set.Vectors = append(set.Vectors, v)
			}
		}
		return set
	}
	var embedErr error
	written, again := false, false
	for start := 0; start < len(missing) && embedErr == nil; {
		chunk := missing[start:min(start+embedChunk, len(missing))]
		cards := make([]string, len(chunk))
		for k, j := range chunk {
			cards[k] = texts[positions[j]]
		}
		var answered [][]float32
		answered, embedErr = t.Embed.Vectors(ctx, cards)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A server that now answers another length under the same name has
		// made what is held another model's: it is dropped, and once,
		// everything is asked again.
		if d := length(answered); d != 0 {
			if held != 0 && d != held {
				clear(found)
				if held = d; embedErr == nil && !again {
					again, start, missing = true, 0, missing[:0]
					for j := range positions {
						missing = append(missing, j)
					}
					continue
				}
			}
			held = d
		}
		embedded := 0
		for k, v := range answered {
			if v != nil {
				found[chunk[k]] = v
				embedded++
			}
		}
		// What has a vector is kept as it comes, so that a training cut short
		// is not begun again from nothing.
		if embedded > 0 {
			if err := t.keep(ctx, tr.task.Library, kept()); err != nil {
				return nil, err
			}
			written = true
		}
		start += len(chunk)
	}
	embedded := 0
	for _, j := range missing {
		if _, ok := found[j]; ok {
			embedded++
		}
	}
	metrics.RecommendEmbedsTotal.WithLabelValues(embedDone).Add(float64(embedded))
	metrics.RecommendEmbedsTotal.WithLabelValues(embedFailed).Add(float64(len(missing) - embedded))

	next := kept()
	// A title that left, with nothing new to write, still leaves the object.
	if !written && len(next.IDs) > 0 && (standing == nil || len(next.IDs) != len(standing.IDs)) {
		if err := t.keep(ctx, tr.task.Library, next); err != nil {
			return nil, err
		}
	}
	switch {
	case embedErr != nil:
		return nil, fmt.Errorf("%w: %w", errNoVectors, embedErr)
	case len(next.IDs) != len(positions) || len(positions) == 0:
		return nil, fmt.Errorf("%w: %d of %d", errNoVectors, len(next.IDs), len(positions))
	}
	byPosition := make([][]float32, len(tr.ids))
	for j, i := range positions {
		byPosition[i] = found[j]
	}
	e, err := content.NewDense(train.EncoderCards, byPosition)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoVectors, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: the cards have vectors", "cards", len(positions), "embedded", embedded)
	return e, nil
}

// length is the length of the first vector there is.
func length(vs [][]float32) int {
	for _, v := range vs {
		if v != nil {
			return len(v)
		}
	}
	return 0
}

// standing is library's vectors object, nil with none or one that fails its
// checks: its cards are embedded again. The error is a store's.
func (t *Trainer) standing(ctx context.Context, library string) (*vectors.Set, error) {
	_, body, err := t.Store.Get(ctx, train.VectorsObject(library))
	switch {
	case errors.Is(err, events.ErrObjectNotFound):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("the vectors object: %w", err)
	}
	defer func() { _ = body.Close() }()
	// Load reads to the object's end, where the store checks its digest.
	set, err := vectors.Load(body, maxVectors)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the standing vectors are not read; every card is embedded again", "err", err)
		return nil, nil
	}
	return set, nil
}

// keep writes library's vectors object. Vectors the file cannot hold are not
// kept, and are embedded again at the next training.
func (t *Trainer) keep(ctx context.Context, library string, set *vectors.Set) error {
	var b bytes.Buffer
	if err := set.Write(&b); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "recommend: the vectors are not kept", "err", err)
		return nil
	}
	_, err := t.Store.Put(ctx, train.VectorsObject(library), &b, events.ObjectMeta{Metadata: map[string]string{
		events.ObjectMetaKeyVersion:   events.RecommendModelsMetaVersion,
		events.ObjectMetaKeyKind:      train.KindVectors,
		events.ObjectMetaKeyWrittenBy: "agent-recommend@" + version.String(),
	}})
	if err != nil {
		return fmt.Errorf("put the vectors object: %w", err)
	}
	return nil
}
