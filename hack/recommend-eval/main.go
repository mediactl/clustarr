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

// Command recommend-eval replays people's own history against the
// recommender's model-free half and says how it would have done: a check
// to run before and after a change to the likeness measure, the taste
// table, the score or the window. It reads dumps, and reaches no cluster.
//
// For each person it builds the profile the recommend agent builds
// (profile.Build), then hides each title they are for (a seed or an edge),
// one at a time, builds the profile again without it and asks where the
// hidden title stands among its library's candidates in the order rows are
// filled in, the steadied score. The mean of those places as a share of
// the candidates is the mean percentile rank: 0% is always first, 50% is
// no better than chance. Beside it stands the same for the community
// rating alone, which is what the order was before 2026-12-29.
//
// It is a guard against making things worse, not a way to tune: on talos,
// 2026-12-29, five people had 38 liked titles between them, and the
// standard error of the mean was about five points.
//
//	k() { kubectl --context admin@talos -n clustarr-system "$@"; }
//	box=$(k get pod -l app.kubernetes.io/component=nats-box -o name | head -1)
//	n=$(k exec $box -- timeout 20 nats kv ls clustarr-recommend-catalog | wc -l)
//	k exec $box -- timeout 60 nats sub '$KV.clustarr-recommend-catalog.>' \
//	    --stream KV_clustarr-recommend-catalog --last-per-subject --raw --count $n > catalog.jsonl
//	k exec $box -- timeout 20 nats kv get clustarr-recommend-signals <account> --raw > sig-<account>.json
//	recommend-eval -catalog catalog.jsonl -signals 'sig-*.json'
//
// The dumps are people's watch histories: keep them out of the tree.
//
// "recommend-eval public" is a second thing: the recommender measured on
// public ratings with the protocol of ADR-0034 (public.go).
package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/score"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "public" {
		runPublic(os.Args[2:])
		return
	}
	catalog := flag.String("catalog", "", "the catalog bucket's values, one title's JSON a line")
	sigs := flag.String("signals", "", "a glob of signals records, one person's JSON a file")
	at := flag.String("now", "", "the time to read the records at (RFC 3339); default the newest record's builtAt")
	top := flag.Int("top", 0, "print this many of each person's Top picks window, by library")
	flag.Parse()
	if *catalog == "" || *sigs == "" {
		flag.Usage()
		os.Exit(2)
	}
	titles, err := readCatalog(*catalog)
	if err != nil {
		fail(err)
	}
	recs, err := readSignals(*sigs)
	if err != nil {
		fail(err)
	}
	now := time.Time{}
	if *at != "" {
		if now, err = time.Parse(time.RFC3339, *at); err != nil {
			fail(err)
		}
	}
	for _, r := range recs {
		if *at == "" && r.BuiltAt.After(now) {
			now = r.BuiltAt
		}
	}
	fmt.Printf("catalog %d titles (%d on the server), %d people, read at %s, taste %s\n\n",
		len(titles), onServer(titles), len(recs), now.Format(time.RFC3339), taste.TasteVersion)

	var all []place
	for _, rec := range recs {
		p := profile.Build(rec, titles, nil, now)
		describe(p, rec, titles, now)
		if *top > 0 {
			printTop(p, titles, *top)
		}
		if window.Thin(p) {
			fmt.Println("  thin: nothing to replay")
			fmt.Println()
			continue
		}
		places := replay(rec, p, titles, now)
		report("  replay", places)
		fmt.Println()
		all = append(all, places...)
	}
	report("everyone", all)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "recommend-eval:", err)
	os.Exit(1)
}

func readCatalog(name string) ([]recommend.Title, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []recommend.Title
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var t recommend.Title
		if err := json.Unmarshal([]byte(line), &t); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if t.ID != "" {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b recommend.Title) int { return strings.Compare(a.ID, b.ID) })
	return out, sc.Err()
}

func readSignals(glob string) ([]signals.Record, error) {
	names, err := filepath.Glob(glob)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no file matches %s", glob)
	}
	var out []signals.Record
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		var r signals.Record
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b signals.Record) int { return cmp.Compare(a.Account, b.Account) })
	return out, nil
}

func onServer(titles []recommend.Title) int {
	n := 0
	for _, t := range titles {
		if t.OnServer {
			n++
		}
	}
	return n
}

type shelf struct {
	section string
	kind    recommend.Kind
}

// shelves are the libraries the catalog holds titles of, by kind.
func shelves(titles []recommend.Title) []shelf {
	seen := map[shelf]bool{}
	var out []shelf
	for _, t := range titles {
		s := shelf{t.Section, t.Kind}
		if t.OnServer && t.Section != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b shelf) int {
		return cmp.Or(strings.Compare(a.section, b.section), strings.Compare(string(a.kind), string(b.kind)))
	})
	return out
}

// describe is a person in a few lines: what their record holds, their
// pools and what they would be listed as wanting. People are named by
// account, never by name.
func describe(p *profile.Profile, rec signals.Record, titles []recommend.Title, now time.Time) {
	roles := map[recommend.Role]int{}
	told := 0
	for _, w := range p.Watched() {
		roles[w.Role]++
		if w.Confidence > 0 {
			told++
		}
	}
	fmt.Printf("account %d: %d titles touched, %d that tell something (%d seeds, %d edges, %d dislikes)\n",
		p.Account(), len(p.Watched()), told, roles[recommend.RoleSeed], roles[recommend.RoleEdge], roles[recommend.RoleDislike])
	for _, s := range shelves(titles) {
		pools := p.Pools(s.section, s.kind)
		if len(pools) == 0 {
			continue
		}
		single, most := 0, 0
		for _, pl := range pools {
			if len(pl.Members) == 1 {
				single++
			}
			most = max(most, len(pl.Members))
		}
		fmt.Printf("  %s (%s): %d pools, %d of one title, the largest of %d\n", s.section, s.kind, len(pools), single, most)
	}
	ws := wants.Work(p, rec, titles, nil, now).Wants
	over := 0
	for _, w := range ws {
		if w.Score >= wants.DefaultMinScore {
			over++
		}
	}
	fmt.Printf("  wants: %d at %.1f or more (%d kept from %.1f) among the catalog's own; %d leads outside it, not looked up here\n",
		over, wants.DefaultMinScore, len(ws), wants.Floor, len(wants.Leads(p, 0)))
}

func printTop(p *profile.Profile, titles []recommend.Title, n int) {
	for _, s := range shelves(titles) {
		w := window.Top(p, s.section, s.kind, window.RebuildSize, nil)
		if len(w.Entries) == 0 {
			continue
		}
		fmt.Printf("  %s (%s), the first %d of %d:\n", s.section, s.kind, min(n, len(w.Entries)), len(w.Entries))
		for _, e := range w.Entries[:min(n, len(w.Entries))] {
			t, _ := p.Title(e.ID)
			fmt.Printf("    %5.2f  aff %+5.2f  conf %.2f  %-9s %s (%d)\n", e.Steadied, e.Affinity, e.Confidence, e.Source, t.Title, t.Year)
		}
	}
}

// place is where a hidden title stood among its library's candidates.
type place struct {
	// ours and theirs are places counted from 0, a tie counting half: by
	// the steadied score, and by the community rating alone.
	ours, theirs float64
	of           int
}

// replay hides each title the person is for and places it.
func replay(rec signals.Record, p *profile.Profile, titles []recommend.Title, now time.Time) []place {
	var out []place
	for _, w := range p.Watched() {
		if !taste.Positive(w.Role) {
			continue
		}
		t, ok := p.Title(w.ID)
		if !ok || !t.OnServer || t.Section == "" {
			continue
		}
		without := rec
		without.Entries = slices.DeleteFunc(slices.Clone(rec.Entries), func(e signals.Entry) bool { return e.ID == w.ID })
		q := profile.Build(without, titles, nil, now)
		cands := q.Candidates(t.Section, t.Kind)
		if !slices.Contains(cands, w.ID) || len(cands) < 2 {
			continue
		}
		mine := q.Score(w.ID).Steadied
		base := score.Community(t.Rating, t.Votes)
		pl := place{of: len(cands) - 1}
		for _, id := range cands {
			if id == w.ID {
				continue
			}
			pl.ours += over(q.Score(id).Steadied, mine)
			if c, ok := q.Title(id); ok {
				pl.theirs += over(score.Community(c.Rating, c.Votes), base)
			}
		}
		out = append(out, pl)
	}
	return out
}

// over counts a candidate standing above the hidden title: 1 above, a half
// level with it.
func over(theirs, mine float64) float64 {
	switch {
	case theirs > mine:
		return 1
	case theirs == mine:
		return 0.5
	}
	return 0
}

func report(label string, places []place) {
	if len(places) == 0 {
		fmt.Printf("%s: no title to hide\n", label)
		return
	}
	line := func(name string, at func(place) float64) {
		var sum, sq float64
		hit20, hit60 := 0, 0
		for _, pl := range places {
			r := at(pl) / float64(pl.of)
			sum += r
			sq += r * r
			if at(pl) < 20 {
				hit20++
			}
			if at(pl) < 60 {
				hit60++
			}
		}
		n := float64(len(places))
		mean := sum / n
		se := math.Sqrt(math.Max(0, sq/n-mean*mean) / n)
		fmt.Printf("%s: %-16s mean percentile rank %5.1f%% (+/- %.1f), in the first 20 %2d of %d, in the first 60 %2d\n",
			label, name, 100*mean, 100*se, hit20, len(places), hit60)
	}
	line("steadied score", func(p place) float64 { return p.ours })
	line("community rating", func(p place) float64 { return p.theirs })
}
