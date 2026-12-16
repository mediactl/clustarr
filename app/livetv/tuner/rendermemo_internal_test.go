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
package tuner

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/m3u"
	"github.com/mediactl/clustarr/pkg/iptv/plexgrid"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

// countBuilds counts the guides built until the test ends.
func countBuilds(t *testing.T) *atomic.Int32 {
	t.Helper()
	var builds atomic.Int32
	orig := buildGuide
	buildGuide = func(w io.Writer, lc []xmltv.LineupChannel, g map[string]xmltv.Guide, from time.Time, days int, e *xmltv.Enricher) error {
		builds.Add(1)
		return orig(w, lc, g, from, days, e)
	}
	t.Cleanup(func() { buildGuide = orig })
	return &builds
}

func liveTVStore(t *testing.T) events.ObjectStore {
	t.Helper()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(context.Background(), events.Default().ForSingleNode()))
	return bus.ObjectStore(events.BucketLiveTV)
}

// guidedConfig is a provider of two channels on the XMLTV guide and two
// blocks, each building its own guide.
func guidedConfig() Config {
	return Config{
		Key: types.NamespacedName{Namespace: "media", Name: "news"}, Server: "http://panel.example", Username: "u", Password: "p", Tuners: 1,
		Blocks:  []BlockConfig{{DeviceID: "dev1", Start: "1", Numbers: []string{"1"}}, {DeviceID: "dev2", Start: "2", Numbers: []string{"2"}}},
		Filters: []filter.Rule{{Name: "all", Type: filter.TypeCustom, Enabled: true}},
		Channels: []ChannelConfig{
			{Object: "a", Key: "t:a", Number: "1", Active: true, Map: &xmltv.Mapping{Guide: GuideName, ChannelID: "a"}},
			{Object: "b", Key: "t:b", Number: "2", Active: true},
		},
	}
}

// guided applies cfg to tn and gives its provider a fetched playlist and a
// fetched guide, both in the store as their fetches leave them, with the
// render Apply asked for held back.
func guided(t *testing.T, tn *Tuner, cfg Config, at time.Time) *provider {
	t.Helper()
	tn.Apply(cfg)
	p := tn.providers[cfg.Key]
	g := xmltv.Guide{
		Channels: []xmltv.Channel{{ID: "a", DisplayNames: []string{"A"}}},
		Programmes: map[string][]xmltv.Programme{"a": {{
			Channel: "a", Start: at.UTC().Truncate(24 * time.Hour).Add(time.Hour), Stop: at.UTC().Truncate(24 * time.Hour).Add(2 * time.Hour),
			Inner: []byte("<title>The News</title>"),
		}}},
	}
	p.mu.Lock()
	p.renderTimer.Stop()
	p.renderTimer = nil
	p.entries = []m3u.Entry{{Key: "t:a", Name: "A", TvgID: "a", URL: "http://upstream/1"}, {Key: "t:b", Name: "B", TvgID: "b", URL: "http://upstream/2"}}
	p.playlistFetched = true
	p.playlist.Hash, p.playlist.FetchedAt = "playlist-1", at
	p.guide = guide{g: g, loaded: true, index: guideIndex(g), wanted: map[string]bool{"a": true}, state: guideState(g, at), next: at.Add(time.Hour)}
	p.mu.Unlock()
	tn.putGuideCache(context.Background(), p, cfg, g, map[string]bool{"a": true}, nil, at)
	return p
}

func surfaces(p *provider) (whole string, blocks map[string]string, snap Snapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	blocks = map[string]string{}
	for id, sf := range p.blocks {
		blocks[id] = sf.guideObject + "@" + sf.guideHash
	}
	return p.storedGuideHash, blocks, cloneSnapshot(p.snap)
}

// A render whose guides would be built from what the last build was made of
// builds none and serves the same: of a start's first render on talos the
// build was all the CPU and 170 MB of heap, for bytes the store held. Each
// thing a guide is built from, changed, builds again.
func TestARenderOfTheSameInputsBuildsNoGuide(t *testing.T) {
	builds := countBuilds(t)
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	clock := now
	tn := New(Options{
		Debounce: time.Hour, Store: liveTVStore(t), Now: func() time.Time { return clock },
		Search: func(context.Context, schema.MetadataRequest) (schema.MetadataResponse, error) {
			return schema.MetadataResponse{}, nil
		},
	})
	cfg := guidedConfig()
	p := guided(t, tn, cfg, now)

	tn.render(p)
	require.Equal(t, int32(3), builds.Load(), "the first render builds the provider's guide and each block's")
	whole, blocks, snap := surfaces(p)
	require.NotEmpty(t, whole)
	require.Len(t, blocks, 2)

	tn.render(p)
	assert.Equal(t, int32(3), builds.Load(), "a render of the same inputs built guides")
	whole2, blocks2, snap2 := surfaces(p)
	assert.Equal(t, whole, whole2)
	assert.Equal(t, blocks, blocks2)
	assert.Equal(t, snap, snap2, "a render that builds nothing reports another state")

	for _, tc := range []struct {
		name   string
		change func()
	}{
		{"a channel's name", func() {
			p.mu.Lock()
			p.cfg.Channels = append([]ChannelConfig(nil), p.cfg.Channels...)
			p.cfg.Channels[1].Name = "B Two"
			p.mu.Unlock()
		}},
		{"the blocks", func() {
			p.mu.Lock()
			p.cfg.Blocks = []BlockConfig{{DeviceID: "dev1", Start: "1", Numbers: []string{"1", "2"}}, {DeviceID: "dev2", Start: "9"}}
			p.mu.Unlock()
		}},
		{"a guide fetch", func() {
			p.mu.Lock()
			p.guide.state.FetchedAt = p.guide.state.FetchedAt.Add(time.Minute)
			p.mu.Unlock()
		}},
		{"the day", func() { clock = clock.Add(24 * time.Hour) }},
		{"a programme's poster", func() {
			p.mu.Lock()
			art := tn.artFor(p)
			p.mu.Unlock()
			art.record("the news|0", artEntry{URL: "http://img.example/news.jpg", Kind: "series", At: clock})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tn.render(p)
			before := builds.Load()
			tn.render(p)
			require.Equal(t, before, builds.Load(), "the render before the change was not at rest")
			tc.change()
			tn.render(p)
			assert.Greater(t, builds.Load(), before, "a change to what the guides are built from built none")
		})
	}

	// A title looked up and not found builds the guide a title not looked
	// up yet does: no build.
	tn.render(p)
	before := builds.Load()
	p.mu.Lock()
	art := tn.artFor(p)
	p.mu.Unlock()
	art.record("no such show|0", artEntry{At: clock})
	tn.render(p)
	assert.Equal(t, before, builds.Load(), "a lookup that found nothing built the guides again")
}

// The first render after a start takes the last build's answer from the
// store: the same lineup, the same guide hashes, no guide built and no
// programme decoded (ADR-0025's "Live TV serving within 10 s").
func TestAStartTakesItsLastRender(t *testing.T) {
	builds := countBuilds(t)
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	store := liveTVStore(t)
	cfg := guidedConfig()

	first := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return now }})
	p := guided(t, first, cfg, now)
	first.render(p)
	require.Equal(t, int32(3), builds.Load())
	whole, blocks, snap := surfaces(p)

	// Another process, twenty minutes on, with the store alone.
	later := now.Add(20 * time.Minute)
	second := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return later }})
	second.Apply(cfg)
	q := second.providers[cfg.Key]
	q.mu.Lock()
	q.renderTimer.Stop()
	q.renderTimer = nil
	require.True(t, q.playlistFetched, "the start did not load the cached playlist")
	require.True(t, q.guide.loaded, "the start did not load the cached guide")
	assert.Nil(t, q.guide.g.Programmes, "the start decoded the guide's programmes")
	assert.Equal(t, 1, q.guide.state.Programmes, "the guide's state lost its programme count")
	q.mu.Unlock()

	second.render(q)
	assert.Equal(t, int32(3), builds.Load(), "the first render after a start built guides the store held")
	whole2, blocks2, snap2 := surfaces(q)
	assert.Equal(t, whole, whole2)
	assert.Equal(t, blocks, blocks2)
	assert.Equal(t, snap.Blocks, snap2.Blocks)
	assert.Equal(t, snap.Lineup, snap2.Lineup)
	assert.Equal(t, snap.Channels, snap2.Channels)
	assert.Equal(t, snap.Guide, snap2.Guide)

	// The day turns: the guides are built, from programmes read back.
	later = now.Add(24 * time.Hour)
	second.render(q)
	assert.Equal(t, int32(6), builds.Load(), "the day's turn built no guide")
	b, ok := second.readGzip(context.Background(), livetvstore.GuideObject(cfg.Key))
	require.True(t, ok)
	assert.NotContains(t, string(b), "The News", "yesterday's programme is in today's guide")
}

// A build that dies after it replaced the store's guides and before it
// recorded them leaves a record that names nothing, so the next start builds.
func TestABuildCutShortLeavesNoAnswer(t *testing.T) {
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	store := liveTVStore(t)
	cfg := guidedConfig()
	tn := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return now }})
	p := guided(t, tn, cfg, now)
	tn.render(p)
	var rec renderRecord
	require.True(t, tn.readJSON(RenderObject(cfg.Key), &rec))
	require.NotEmpty(t, rec.Inputs)

	orig := buildGuide
	t.Cleanup(func() { buildGuide = orig })
	buildGuide = func(io.Writer, []xmltv.LineupChannel, map[string]xmltv.Guide, time.Time, int, *xmltv.Enricher) error {
		panic("the process dies here")
	}
	p.mu.Lock()
	p.guide.state.FetchedAt = p.guide.state.FetchedAt.Add(time.Minute)
	p.mu.Unlock()
	assert.Panics(t, func() { tn.render(p) })
	rec = renderRecord{}
	require.True(t, tn.readJSON(RenderObject(cfg.Key), &rec))
	assert.Empty(t, rec.Inputs, "the record still names guides a build had begun to replace")
}

// Every field of guideInputs moves its digest: one that did not would be a
// thing the guides are built from that a change to builds nothing for.
func TestEveryGuideInputMovesTheDigest(t *testing.T) {
	base := guideInputs{
		Version: 1, From: 1, Days: 1, GuideLoaded: false, GuideAt: 1,
		Channels: []xmltv.LineupChannel{{Number: "1"}}, Blocks: []BlockConfig{{DeviceID: "d"}},
		GridOf: map[string]string{"1": "k"}, Grids: map[string]string{"k": "x"}, Art: "a",
	}
	other := guideInputs{
		Version: 2, From: 2, Days: 2, GuideLoaded: true, GuideAt: 2,
		Channels: []xmltv.LineupChannel{{Number: "2"}}, Blocks: []BlockConfig{{DeviceID: "e"}},
		GridOf: map[string]string{"1": "l"}, Grids: map[string]string{"k": "y"}, Art: "b",
	}
	typ := reflect.TypeFor[guideInputs]()
	for i := range typ.NumField() {
		in := base
		reflect.ValueOf(&in).Elem().Field(i).Set(reflect.ValueOf(other).Field(i))
		assert.NotEqual(t, base.digest(), in.digest(), "guideInputs.%s does not move the digest", typ.Field(i).Name)
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[xmltv.LineupChannel](), reflect.TypeFor[BlockConfig](), reflect.TypeFor[xmltv.Mapping]()} {
		for i := range typ.NumField() {
			f := typ.Field(i)
			assert.True(t, f.IsExported(), "%s.%s is not in the digest: it is not exported", typ.Name(), f.Name)
			assert.NotEqual(t, "-", f.Tag.Get("json"), "%s.%s is not in the digest", typ.Name(), f.Name)
		}
	}
}

// A grid's identity is told without reading it: what the fetch pass
// recorded, else the store's word, "" for one with no object; a grid
// stored again has another.
func TestAGridIsNamedWithoutBeingRead(t *testing.T) {
	store := liveTVStore(t)
	tn := New(Options{Store: store})
	key := types.NamespacedName{Namespace: "media", Name: "news"}
	p := &provider{key: key}
	progs := []plexgrid.Programme{{Start: time.Unix(0, 0), Stop: time.Unix(3600, 0)}}
	digest, err := tn.putGrid(context.Background(), key, "k", progs)
	require.NoError(t, err)

	ids, ok := tn.gridIdentities(p, []string{"k", "none"})
	require.True(t, ok)
	assert.Equal(t, gridObject{digest: digest}.identity(), ids["k"])
	assert.Empty(t, ids["none"])
	p.mu.Lock()
	_, kept := p.grids.fetched["k"]
	p.mu.Unlock()
	assert.True(t, kept, "the store's word for a grid is not kept for the fetch pass")

	_, seen, ok := tn.loadGridsSeen(p, []string{"k", "none"}, time.Unix(0, 0))
	require.True(t, ok)
	assert.Equal(t, ids, seen, "a grid read has another identity than the one it was named by")

	// Stored again behind what the fetch pass recorded (a pass whose
	// configuration was replaced keeps nothing): the store's word is asked.
	progs = append(progs, plexgrid.Programme{Start: time.Unix(3600, 0), Stop: time.Unix(7200, 0)})
	_, err = tn.putGrid(context.Background(), key, "k", progs)
	require.NoError(t, err)
	ids2, ok := tn.gridIdentities(p, []string{"k"})
	require.True(t, ok)
	assert.NotEqual(t, ids["k"], ids2["k"], "a grid stored again is named as it was")

	// A grid the pass found nothing for is not read, so it is named as none.
	p.mu.Lock()
	delete(p.grids.fetched, "k")
	p.grids.retry = map[string]time.Time{"k": time.Unix(1, 0)}
	p.mu.Unlock()
	ids3, ok := tn.gridIdentities(p, []string{"k"})
	require.True(t, ok)
	assert.Empty(t, ids3["k"])
	_, seen, _ = tn.loadGridsSeen(p, []string{"k"}, time.Unix(0, 0))
	assert.Equal(t, ids3, seen)
}

// guideBuildVersion is in every render's inputs so that a change to what
// the build writes builds every provider's guides again. This holds the
// two together: the bytes of one fixed build, by version.
func TestGuideBuildVersionMovesWithItsOutput(t *testing.T) {
	from := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	prog := func(ch string, startHour int, inner string) xmltv.Programme {
		return xmltv.Programme{Channel: ch, Start: from.Add(time.Duration(startHour) * time.Hour), Stop: from.Add(time.Duration(startHour+1) * time.Hour), Inner: []byte(inner)}
	}
	guides := map[string]xmltv.Guide{GuideName: {
		Channels: []xmltv.Channel{{ID: "sports", DisplayNames: []string{"Sports One"}, Icon: "http://logo.example/s.png"}, {ID: "movies", DisplayNames: []string{"Movies"}}},
		Programmes: map[string][]xmltv.Programme{
			"sports": {
				prog("sports", 1, `<title>NBA Basketball</title><sub-title>Los Angeles Lakers at Boston Celtics</sub-title><category>Sports</category>`),
				prog("sports", 2, `<title>Premier League Soccer: Arsenal vs. Chelsea</title><desc>Live from London.</desc>`),
				prog("sports", 3, `<title>SportsCenter</title><episode-num system="xmltv_ns">3.11.</episode-num>`),
				prog("sports", 4, `<title>SportsCenter</title><previously-shown/>`),
				// What xmltv's tidy pass changes: a listing with no length at
				// the start of its twin, and one that runs into the next.
				{Channel: "sports", Start: from.Add(6 * time.Hour), Stop: from.Add(6 * time.Hour), Inner: []byte(`<title>Golf Central</title>`)},
				{Channel: "sports", Start: from.Add(6 * time.Hour), Stop: from.Add(8 * time.Hour), Inner: []byte(`<title>Golf Central</title>`)},
				prog("sports", 7, `<title>College Football Replay</title>`),
			},
			"movies": {
				prog("movies", 1, `<title>Heat</title><date>1995</date><category>Movie</category>`),
				prog("movies", 3, `<title>The News at Ten</title><category>News</category>`),
				prog("movies", 4, `<title>To Be Announced</title>`),
			},
		},
	}}
	lineup := []xmltv.LineupChannel{
		{Number: "1", Name: "Sports One", Group: "Sports", Logo: "http://logo.example/s.png", Map: &xmltv.Mapping{Guide: GuideName, ChannelID: "sports"}},
		{Number: "2", Name: "Movies", Group: "Movies", Map: &xmltv.Mapping{Guide: GuideName, ChannelID: "movies"}},
		{Number: "3", Name: "Movies +1", Group: "Movies", TimeshiftMinutes: 60, Map: &xmltv.Mapping{Guide: GuideName, ChannelID: "movies"}},
		{Number: "4", Name: "No Guide", DummyMinutes: 120},
	}
	e := &xmltv.Enricher{Art: func(q xmltv.ArtQuery) (xmltv.Art, bool) {
		if q.Title == "Heat" {
			return xmltv.Art{URL: "http://img.example/heat.jpg", Kind: xmltv.ArtKind("movie")}, true
		}
		return xmltv.Art{}, false
	}}
	var b bytes.Buffer
	require.NoError(t, xmltv.BuildGuideWith(&b, lineup, guides, from, guideDays, e))
	ix, err := livetvstore.IndexGuide(bytes.NewReader(b.Bytes()), from)
	require.NoError(t, err)
	index, err := json.Marshal(ix)
	require.NoError(t, err)
	sum := sha256.New()
	sum.Write(b.Bytes())
	sum.Write(index)
	got := hex.EncodeToString(sum.Sum(nil))

	want := map[int]string{
		2: "4d28ae4411ee64a4bed74f7259975485c3336bb997a750ee4a1655316d37a049",
	}
	assert.Equal(t, want[guideBuildVersion], got,
		"the guide build writes other bytes for the same inputs: raise guideBuildVersion and record its sum here, or every provider serves its last guide until the day turns")
}

// failingStore fails the puts of the names in fail.
type failingStore struct {
	events.ObjectStore
	fail map[string]bool
}

func (s *failingStore) Put(ctx context.Context, name string, r io.Reader, meta events.ObjectMeta) (events.ObjectInfo, error) {
	if s.fail[name] {
		return events.ObjectInfo{}, errors.New("the store is away")
	}
	return s.ObjectStore.Put(ctx, name, r, meta)
}

// A record is an answer only while the store holds what it names as its
// build left it: a guide removed, a guide replaced behind the record, or a
// guide whose put failed each build again.
func TestARecordThatOutlivedItsObjectsBuilds(t *testing.T) {
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	cfg := guidedConfig()
	block := livetvstore.GuideBlockObject(cfg.Key, "dev2")
	ctx := context.Background()

	for _, tc := range []struct {
		name   string
		break_ func(t *testing.T, store events.ObjectStore)
	}{
		{"a block's guide removed", func(t *testing.T, store events.ObjectStore) {
			require.NoError(t, store.Delete(ctx, block))
		}},
		{"the whole guide replaced", func(t *testing.T, store events.ObjectStore) {
			_, err := store.Put(ctx, livetvstore.GuideObject(cfg.Key), strings.NewReader("other bytes"), objectMeta(livetvstore.GuideObject(cfg.Key), "application/xml"))
			require.NoError(t, err)
		}},
		{"the index removed", func(t *testing.T, store events.ObjectStore) {
			require.NoError(t, store.Delete(ctx, livetvstore.GuideIndexObject(cfg.Key)))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := countBuilds(t)
			store := liveTVStore(t)
			tn := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return now }})
			p := guided(t, tn, cfg, now)
			tn.render(p)
			tn.render(p)
			require.Equal(t, int32(3), builds.Load(), "the second render was not at rest")
			tc.break_(t, store)
			tn.render(p)
			assert.Equal(t, int32(6), builds.Load(), "a render kept an answer the store no longer holds")
			_, err := store.Info(ctx, block)
			assert.NoError(t, err, "the build did not put the block's guide back")
		})
	}

	t.Run("a guide's put failed", func(t *testing.T) {
		builds := countBuilds(t)
		store := &failingStore{ObjectStore: liveTVStore(t), fail: map[string]bool{block: true}}
		tn := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return now }})
		p := guided(t, tn, cfg, now)
		tn.render(p)
		require.Equal(t, int32(3), builds.Load())
		var rec renderRecord
		require.True(t, tn.readJSON(RenderObject(cfg.Key), &rec))
		assert.Empty(t, rec.Inputs, "a build whose guide was not stored recorded an answer")
		tn.render(p)
		assert.Equal(t, int32(6), builds.Load(), "the render after a failed put kept its guides")

		// The store back: the guide the failed put left out is written,
		// though its hash has not moved, and the render after rests.
		store.fail = nil
		tn.render(p)
		_, err := store.Info(ctx, block)
		require.NoError(t, err, "a guide whose put failed is never written while its hash stands")
		at := builds.Load()
		tn.render(p)
		assert.Equal(t, at, builds.Load())
	})
}

// A guide built as a stream is the guide built into a buffer: the same
// hash, the same gzipped bytes and the same index, whatever sizes the
// builder writes in; and an indexer that stops early does not stall it.
func TestAStreamedGuideIsTheBufferedGuide(t *testing.T) {
	from := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	var doc bytes.Buffer
	doc.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<tv generator-info-name="clustarr">` + "\n")
	for i := range 4000 {
		fmt.Fprintf(&doc, `<channel id="%d"><display-name>Channel %d</display-name></channel>`+"\n", i, i)
	}
	for i := range 20000 {
		fmt.Fprintf(&doc, `<programme start="20261128%02d0000 +0000" stop="20261128%02d0000 +0000" channel="%d"><title>Show %d</title></programme>`+"\n", i%23, i%23+1, i%4000, i)
	}
	doc.WriteString("</tv>\n")
	raw := doc.Bytes()

	// The buffered build, as it was: the bytes, then hashed, gzipped, indexed.
	var zb bytes.Buffer
	zw := gzip.NewWriter(&zb)
	_, _ = zw.Write(raw)
	require.NoError(t, zw.Close())
	wantIndex, err := livetvstore.IndexGuide(bytes.NewReader(raw), from)
	require.NoError(t, err)

	for _, chunk := range []int{1 << 20, 4096, 37} {
		got := streamGuide(true, from, func(w io.Writer) error {
			for b := raw; len(b) > 0; {
				n := min(chunk, len(b))
				if _, err := w.Write(b[:n]); err != nil {
					return err
				}
				b = b[n:]
			}
			return nil
		})
		require.NoError(t, got.indexErr)
		assert.Equal(t, sha(raw), got.hash, "chunk %d", chunk)
		assert.True(t, bytes.Equal(zb.Bytes(), got.gz), "chunk %d: the gzipped bytes differ from the buffered build's", chunk)
		assert.Equal(t, wantIndex, got.index, "chunk %d", chunk)
	}

	// Not a guide: the indexer gives up at once, and the build still ends.
	done := make(chan builtGuide, 1)
	go func() {
		done <- streamGuide(true, from, func(w io.Writer) error {
			_, err := w.Write(bytes.Repeat([]byte("<<<not xml "), 200000))
			return err
		})
	}()
	select {
	case got := <-done:
		assert.Error(t, got.indexErr)
		assert.NotEmpty(t, got.hash)
	case <-time.After(10 * time.Second):
		t.Fatal("a build whose indexer stopped early never ended")
	}
}

// An indexer that panics mid-stream is on a goroutine of its own, outside
// the render's recover: the build still ends, its guide is stored with no
// index, and no record names it, so the next render builds again.
func TestAnIndexerThatPanicsDoesNotTakeTheBuildWithIt(t *testing.T) {
	orig := indexGuide
	t.Cleanup(func() { indexGuide = orig })
	indexGuide = func(r io.Reader, _ time.Time) (livetvstore.GuideIndex, error) {
		_, _ = r.Read(make([]byte, 16))
		panic("an index nobody expected")
	}
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	cfg := guidedConfig()
	store := liveTVStore(t)
	tn := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return now }})
	p := guided(t, tn, cfg, now)
	done := make(chan struct{})
	go func() { tn.render(p); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a build whose indexer panicked never ended")
	}
	_, err := store.Info(context.Background(), livetvstore.GuideObject(cfg.Key))
	require.NoError(t, err, "the guide was not stored")
	_, err = store.Info(context.Background(), livetvstore.GuideIndexObject(cfg.Key))
	assert.Error(t, err, "an index was stored from an indexer that panicked")
	var rec renderRecord
	require.True(t, tn.readJSON(RenderObject(cfg.Key), &rec))
	assert.Empty(t, rec.Inputs, "a build with no index recorded an answer")
}

// A build that fails partway stores nothing and records no answer: the
// devices keep the guide the store holds, and the next render builds again.
// Recorded, its truncated guide would be kept across starts until an input
// changed.
func TestABuildCutShortByItsBuilderStoresNothing(t *testing.T) {
	now := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	cfg := guidedConfig()
	store := liveTVStore(t)
	tn := New(Options{Debounce: time.Hour, Store: store, Now: func() time.Time { return now }})
	p := guided(t, tn, cfg, now)
	tn.render(p)
	whole, blocks, _ := surfaces(p)
	before, ok := tn.readGzip(context.Background(), livetvstore.GuideObject(cfg.Key))
	require.True(t, ok)

	orig := buildGuide
	t.Cleanup(func() { buildGuide = orig })
	buildGuide = func(w io.Writer, lc []xmltv.LineupChannel, g map[string]xmltv.Guide, from time.Time, days int, e *xmltv.Enricher) error {
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><tv><channel id="1">`)
		return errors.New("the builder gave up")
	}
	p.mu.Lock()
	p.guide.state.FetchedAt = p.guide.state.FetchedAt.Add(time.Minute) // an input moved: this render builds
	p.mu.Unlock()
	tn.render(p)

	after, ok := tn.readGzip(context.Background(), livetvstore.GuideObject(cfg.Key))
	require.True(t, ok)
	assert.Equal(t, string(before), string(after), "a guide cut short replaced the stored one")
	whole2, blocks2, _ := surfaces(p)
	assert.Equal(t, whole, whole2, "the devices are told of a guide that was not stored")
	assert.Equal(t, blocks, blocks2)
	var rec renderRecord
	require.True(t, tn.readJSON(RenderObject(cfg.Key), &rec))
	assert.Empty(t, rec.Inputs, "a build cut short recorded an answer")

	// The builder back: the next render builds and records.
	buildGuide = orig
	tn.render(p)
	rec = renderRecord{}
	require.True(t, tn.readJSON(RenderObject(cfg.Key), &rec))
	assert.NotEmpty(t, rec.Inputs)
}
