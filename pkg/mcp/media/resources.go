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

package media

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// Instructions is what a client is told when it connects (§6.5): the
// server's nature, the id and row formats, and what to read first.
const Instructions = `clustarr-media is a read-only view of one person's film and television library and their taste. It changes nothing.
A title's id is a letter and its TMDB id: m603 is a movie, s1396 a series. The same id is used in every resource, argument and answer.
A row reads: id · title (year) · genres · minutes · certification · community rating · keywords, then the person's score for it, the pool it fits best, and where the title is: on the server or not, and what they did with it.
fit_titles checks a title against one pool: use it on a title a tool showed you before you put it on a row.
Read clustarr://me/ledger before recommending anything. Everything known before the question is a resource; use a tool only for what the resources do not hold.`

// resource's annotations (§6.2): the assistant reads them, at a priority.
func ann(priority float64, modified time.Time) *mcp.Annotations {
	a := &mcp.Annotations{Audience: []mcp.Role{"assistant"}, Priority: priority}
	if !modified.IsZero() {
		a.LastModified = modified.UTC().Format(time.RFC3339)
	}
	return a
}

type listed struct {
	uri, name, title, desc string
	priority               float64
	at                     func() time.Time
	text                   func(ctx context.Context) (string, error)
}

func (s *Server) addResources() {
	now := func() time.Time { return s.p.Taste.Now() }
	ledgerAt := func() time.Time { return cmp0(s.p.Memory.LedgerAt, now()) }
	lst := []listed{
		{URILedger, "ledger", "The ledger", "Every title that says something about their taste, with a class and the evidence for it.", 1.0, ledgerAt, s.ledgerText},
		{URIProfile, "profile", "Profile", "What they said about themselves: birth year, sex, region, politics, likes, avoids and notes, in one paragraph. Context for the order of what is eligible, never a reason.", 0.9, func() time.Time { return cmp0(s.p.Signals.ChangedAt, now()) }, s.profileText},
		{URIPools, "pools", "Pools", "Watched titles that resemble each other, grouped: each pool's name, weight, seeds, edge titles and ethos.", 1.0, ledgerAt, s.poolsText},
		{URIDislikes, "dislikes", "Dislikes", "What they turned off, each with what it resembles.", 0.9, ledgerAt, s.dislikesText},
		{URIActivity, "activity", "Activity since the ledger", "Plays and ratings since the ledger was written, oldest first.", 0.9, func() time.Time { return cmp0(s.p.Signals.ChangedAt, now()) }, s.activityText},
		{URINotes, "notes", "Notes", "The model's notes on this person.", 0.9, func() time.Time { return cmp0(s.p.Memory.UpdatedAt, now()) }, s.notesText},
		{URIRatings, "ratings", "Ratings", "Every title they rated, with their centre and spread.", 0.8, func() time.Time { return cmp0(s.p.Signals.ChangedAt, now()) }, s.ratingsText},
		{URIHabits, "habits", "Habits", "What their history says in aggregate: genres, length, certification, how they rate.", 0.6, ledgerAt, s.habitsText},
		{URIArrivals, "arrivals", "New arrivals", "Titles added in the last 30 days, with their state for each.", 0.4, now, s.arrivalsText},
		{URIRows, "rows", "Rows to order", "The rows beside Top picks, formed with no model: each row's candidates, one line each, in their present order.", 0.9, now, s.rowsText},
		{URIOverview, "overview", "Library overview", "The sections they can play, and counts by kind, genre, decade and language.", 0.3, now, s.overviewText},
	}
	for _, r := range lst {
		s.MCP.AddResource(&mcp.Resource{
			URI: r.uri, Name: r.name, Title: r.title, Description: r.desc, MIMEType: "text/plain",
			Annotations: ann(r.priority, r.at()),
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			text, err := r.text(ctx)
			if err != nil {
				return nil, err
			}
			return contents(req.Params.URI, "text/plain", text), nil
		})
	}
	// Templates: the index is first, so it is tried before the item that
	// would also read "index" as an id.
	tmpl := func(uri, name, desc, mime string, h func(context.Context, *url.URL) (string, string, error)) {
		s.MCP.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: uri, Name: name, Description: desc, MIMEType: mime,
			Annotations: ann(0.5, now()),
		}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			u, err := url.Parse(req.Params.URI)
			if err != nil {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			text, m, err := h(ctx, u)
			if err != nil {
				return nil, err
			}
			return contents(req.Params.URI, m, text), nil
		})
	}
	tmpl("clustarr://library/{kind}/index{?state,cursor}", "library-index",
		"Every title of a kind the person can play, a row each, in columns. Too long to read whole: filter it.", "application/json", s.indexHandler)
	tmpl("clustarr://library/{kind}/{id}", "library-item",
		"One title on the server: everything known about it and what this person did with it.", "application/json", s.itemHandler())
	tmpl("clustarr://title/{kind}/{id}", "title",
		"A title the server lacks: the provider's document in the same shape.", "application/json", s.itemHandler())
	tmpl("clustarr://me/shelf/{collection}", "shelf",
		"One row: its picks and reasons, what became of earlier picks, the passed-over titles.", "text/plain", s.shelfHandler)
	tmpl("clustarr://me/pool/{pool}", "pool",
		"One pool: its members by role, its floor, its ethos and its panels' picks.", "text/plain", s.poolHandler)
	tmpl("clustarr://me/window/{collection}{?size}", "window",
		"A row's opening candidates by its own recipe, worked out when read.", "text/plain", s.windowHandler)
}

func contents(uri, mime, text string) *mcp.ReadResourceResult {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mime, Text: text}}}
}

func cmp0(t, def time.Time) time.Time {
	if t.IsZero() {
		return def
	}
	return t
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.DateOnly)
}

// name is a title's name and year by id, or the id.
func (s *Server) name(id string) string {
	t, ok := s.byID[id]
	if !ok {
		if t, ok = s.p.Taste.Title(id); !ok {
			return id
		}
	}
	if t.Year > 0 {
		return fmt.Sprintf("%s (%d)", t.Title, t.Year)
	}
	return t.Title
}

// ---- me/* ----

func (s *Server) ledgerText(context.Context) (string, error) {
	if s.p.Ledger == "" {
		return "No ledger yet: nothing they watched or rated is in the library.", nil
	}
	return s.p.Ledger, nil
}

func (s *Server) habitsText(context.Context) (string, error) {
	if s.p.Habits == "" {
		return "No habits yet.", nil
	}
	return s.p.Habits, nil
}

func (s *Server) dislikesText(context.Context) (string, error) {
	if s.p.Dislikes != "" {
		return s.p.Dislikes, nil
	}
	var lines []string
	for _, w := range s.p.Taste.Watched() {
		if w.Role != recommend.RoleDislike && w.Class != recommend.ClassDisliked {
			continue
		}
		line := w.ID + " " + s.name(w.ID)
		if t, ok := s.byID[w.ID]; ok && len(t.Genres) > 0 {
			line += " · " + strings.Join(t.Genres, ", ")
		}
		if w.Rated {
			line += fmt.Sprintf(" · rated %d", w.Rating)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "No dislikes.", nil
	}
	return strings.Join(lines, "\n"), nil
}

func (s *Server) activityText(context.Context) (string, error) {
	since := s.p.Memory.LedgerAt
	type ev struct {
		at   time.Time
		line string
	}
	var evs []ev
	for _, e := range s.p.Signals.Entries {
		name := e.ID + " " + s.name(e.ID)
		if e.LastAt.After(since) && (e.Plays > 0 || e.Episodes > 0 || e.Marked) {
			what := "played"
			if e.Watched() {
				what = "watched"
			}
			evs = append(evs, ev{e.LastAt, fmt.Sprintf("%s  %s %s", day(e.LastAt), what, name)})
		}
		if e.Rated && e.RatedAt.After(since) {
			evs = append(evs, ev{e.RatedAt, fmt.Sprintf("%s  rated %s %d", day(e.RatedAt), name, e.Rating)})
		}
	}
	if len(evs) == 0 {
		return "Nothing since the ledger was written.", nil
	}
	slices.SortStableFunc(evs, func(a, b ev) int { return cmp.Or(a.at.Compare(b.at), strings.Compare(a.line, b.line)) })
	lines := make([]string, len(evs))
	for i, e := range evs {
		lines[i] = e.line
	}
	return strings.Join(lines, "\n"), nil
}

func (s *Server) notesText(context.Context) (string, error) {
	if len(s.p.Memory.Notes) == 0 {
		return "No notes yet. Add what the evidence shows after you choose.", nil
	}
	var lines []string
	for _, n := range s.p.Memory.Notes {
		line := fmt.Sprintf("n%d [%s] %s", n.N, n.Strength, n.Text)
		if n.Pool != "" {
			line += " (pool " + n.Pool + ")"
		}
		if len(n.Evidence) > 0 {
			line += " · evidence " + strings.Join(n.Evidence, ", ")
		}
		if n.Hits != 0 {
			line += fmt.Sprintf(" · hits %d", n.Hits)
		}
		line += " · since " + day(n.Since)
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func (s *Server) ratingsText(context.Context) (string, error) {
	type rated struct {
		line string
		at   time.Time
	}
	var rs []rated
	var vals []float64
	for _, e := range s.p.Signals.Entries {
		if !e.Rated {
			continue
		}
		vals = append(vals, float64(e.Rating))
		line := fmt.Sprintf("%s %s · rated %d on %s", e.ID, s.name(e.ID), e.Rating, day(e.RatedAt))
		if w, ok := s.p.Taste.Weight(e.ID); ok && w.Class != "" {
			line += " · " + string(w.Class)
		}
		rs = append(rs, rated{line, e.RatedAt})
	}
	if len(rs) == 0 {
		return "They have rated nothing.", nil
	}
	slices.SortStableFunc(rs, func(a, b rated) int { return b.at.Compare(a.at) })
	centre, spread := centreSpread(vals)
	lines := []string{fmt.Sprintf("%d ratings; centre %.1f, spread %.1f (Plex's 0 to 10).", len(rs), centre, spread)}
	for _, r := range rs {
		lines = append(lines, r.line)
	}
	return strings.Join(lines, "\n"), nil
}

func centreSpread(v []float64) (centre, spread float64) {
	if len(v) == 0 {
		return 0, 0
	}
	c := slices.Clone(v)
	slices.Sort(c)
	if n := len(c); n%2 == 1 {
		centre = c[n/2]
	} else {
		centre = (c[n/2-1] + c[n/2]) / 2
	}
	var sum float64
	for _, x := range v {
		sum += x
	}
	mean := sum / float64(len(v))
	var ss float64
	for _, x := range v {
		ss += (x - mean) * (x - mean)
	}
	return centre, math.Sqrt(ss / float64(len(v)))
}

func (s *Server) poolsText(context.Context) (string, error) {
	var b strings.Builder
	n := 0
	for _, kind := range recommend.Kinds {
		for _, sec := range s.sections[kind] {
			for _, p := range s.p.Taste.Pools(sec, kind) {
				n++
				b.WriteString(s.poolHead(p))
				b.WriteString("\n")
			}
		}
	}
	if n == 0 {
		return "No pools yet: too few weighted titles.", nil
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// poolName is the pool's name: the model's, else the registry's.
func (s *Server) poolName(p recommend.Pool) (name, ethos string, kw []string) {
	name, ethos, kw = p.Name, p.Ethos, p.EthosKeywords
	if mp, ok := s.p.Memory.Pool(p.ID); ok {
		name, ethos, kw = cmpStr(name, mp.Name), cmpStr(ethos, mp.Ethos), cmpList(kw, mp.EthosKeywords)
	}
	return name, ethos, kw
}

func cmpStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func cmpList(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	return b
}

func (s *Server) poolHead(p recommend.Pool) string {
	name, ethos, kw := s.poolName(p)
	var seeds, edges []string
	for _, m := range p.Members {
		switch m.Role {
		case recommend.RoleSeed:
			seeds = append(seeds, m.ID+" "+s.name(m.ID))
		case recommend.RoleEdge:
			edges = append(edges, m.ID+" "+s.name(m.ID))
		}
	}
	head := fmt.Sprintf("%s (%s, %s) weight %.1f, mood %.1f", p.ID, p.Kind, p.Section, p.Weight, p.MoodWeight)
	if p.Trend {
		head += ", a trend"
	}
	if name != "" {
		head += ` · "` + name + `"`
	}
	lines := []string{head, "  seeds: " + strings.Join(seeds, "; ")}
	if len(edges) > 0 {
		lines = append(lines, "  edge: "+strings.Join(edges, "; "))
	}
	if ethos != "" {
		lines = append(lines, "  ethos: "+ethos)
	}
	if len(kw) > 0 {
		lines = append(lines, "  ethos keywords: "+strings.Join(kw, ", "))
	}
	return strings.Join(lines, "\n")
}

func (s *Server) arrivalsText(context.Context) (string, error) {
	now := s.now()
	var ts []recommend.Title
	for _, t := range s.p.Titles {
		if t.OnServer && !t.AddedAt.IsZero() && now.Sub(t.AddedAt) <= window.ArrivalDays*24*time.Hour {
			ts = append(ts, t)
		}
	}
	if len(ts) == 0 {
		return "Nothing arrived in the last 30 days.", nil
	}
	slices.SortStableFunc(ts, func(a, b recommend.Title) int {
		return cmp.Or(b.AddedAt.Compare(a.AddedAt), strings.Compare(a.ID, b.ID))
	})
	if len(ts) > 40 {
		ts = ts[:40]
	}
	lines := make([]string, len(ts))
	for i, t := range ts {
		lines[i] = window.Head(t) + " · " + s.stateOf(t) + " · added " + day(t.AddedAt)
	}
	return strings.Join(lines, "\n"), nil
}

func (s *Server) overviewText(context.Context) (string, error) {
	genres, decades, langs := map[string]int{}, map[string]int{}, map[string]int{}
	counts := map[string]int{}
	for _, t := range s.p.Titles {
		counts[string(t.Kind)+" in "+t.Section]++
		for _, g := range t.Genres {
			genres[strings.ToLower(g)]++
		}
		if t.Year > 0 {
			decades[strconv.Itoa(int(t.Year)/10*10)+"s"]++
		}
		if t.Language != "" {
			langs[t.Language]++
		}
	}
	var b strings.Builder
	b.WriteString("Sections they can play: ")
	b.WriteString(strings.Join(countLines(counts), "; "))
	b.WriteString("\nGenres: " + strings.Join(countLines(genres), ", "))
	b.WriteString("\nDecades: " + strings.Join(countLines(decades), ", "))
	b.WriteString("\nOriginal languages: " + strings.Join(countLines(langs), ", "))
	return b.String(), nil
}

// countLines are "name n", most first.
func countLines(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int { return cmp.Or(cmp.Compare(m[b], m[a]), strings.Compare(a, b)) })
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = fmt.Sprintf("%s %d", k, m[k])
	}
	return out
}

// ---- templates ----

// pathPart is the segment after the last slash, unescaped.
func pathPart(u *url.URL) string {
	p := strings.TrimRight(u.Path, "/")
	v, err := url.PathUnescape(p[strings.LastIndex(p, "/")+1:])
	if err != nil {
		return ""
	}
	return v
}

// IndexPage is how many rows one page of the index holds.
const IndexPage = 200

func (s *Server) indexHandler(_ context.Context, u *url.URL) (string, string, error) {
	// clustarr://library/<kind>/index: the kind is the host-less path's
	// first segment.
	segs := strings.Split(strings.Trim(u.Host+u.Path, "/"), "/")
	if len(segs) < 3 {
		return "", "", mcp.ResourceNotFoundError(u.String())
	}
	kind, ok := kindOf(segs[1])
	if !ok {
		return "", "", advise("Unknown kind %q. Use movie or series.", segs[1])
	}
	state := u.Query().Get("state")
	if state == "" {
		state = "any"
	}
	if !slices.Contains([]string{"any", "unwatched", "watched"}, state) {
		return "", "", advise("Unknown state %q. Use any, unwatched or watched.", state)
	}
	offset, _ := strconv.Atoi(u.Query().Get("cursor"))
	var ts []recommend.Title
	for _, t := range s.p.Titles {
		if t.Kind != kind {
			continue
		}
		e, touched := s.p.Signals.Entry(t.ID)
		watched := touched && e.Watched()
		if (state == "watched" && !watched) || (state == "unwatched" && watched) {
			continue
		}
		ts = append(ts, t)
	}
	slices.SortStableFunc(ts, func(a, b recommend.Title) int { return strings.Compare(a.ID, b.ID) })
	total := len(ts)
	offset = max(0, min(offset, total))
	end := min(offset+IndexPage, total)
	rows := make([][]any, 0, end-offset)
	for _, t := range ts[offset:end] {
		var yours any
		var class any
		if e, ok := s.p.Signals.Entry(t.ID); ok && e.Rated {
			yours = e.Rating
		}
		if w, ok := s.p.Taste.Weight(t.ID); ok && w.Class != "" {
			class = string(w.Class)
		}
		st := "unwatched"
		if e, ok := s.p.Signals.Entry(t.ID); ok && e.Touched() {
			st = "started"
			if e.Watched() {
				st = "watched"
			}
		}
		rows = append(rows, []any{t.ID, t.Title, t.Year, strings.Join(t.Genres, ", "), t.Runtime, t.Certification, t.Rating, st, yours, class, day(t.AddedAt)})
	}
	out := map[string]any{
		"columns": []string{"id", "title", "year", "genres", "runtime", "certification", "rating", "state", "yours", "class", "added"},
		"rows":    rows, "total": total,
	}
	if end < total {
		out["next"] = strconv.Itoa(end)
	}
	b, err := json.Marshal(out)
	return string(b), "application/json", err
}

// item is a title in full (§6.2): everything known of it, the franchise
// beside it and what the person did with it.
func (s *Server) item(t recommend.Title) map[string]any {
	m := map[string]any{"id": t.ID, "kind": t.Kind, "title": t.Title}
	put := func(k string, v any) {
		switch x := v.(type) {
		case string:
			if x == "" {
				return
			}
		case int32:
			if x == 0 {
				return
			}
		case float64:
			if x == 0 {
				return
			}
		case []string:
			if len(x) == 0 {
				return
			}
		}
		m[k] = v
	}
	put("year", t.Year)
	ids := map[string]any{"tmdb": t.TmdbID}
	if t.ImdbID != "" {
		ids["imdb"] = t.ImdbID
	}
	if t.TvdbID != 0 {
		ids["tvdb"] = t.TvdbID
	}
	m["ids"] = ids
	put("genres", t.Genres)
	put("keywords", t.Keywords)
	put("summary", clip(t.Summary, 600))
	put("tagline", t.Tagline)
	put("runtime", t.Runtime)
	put("certification", t.Certification)
	put("language", t.Language)
	put("countries", t.Countries)
	if t.Rating > 0 {
		m["ratings"] = map[string]any{"tmdb": t.Rating}
		m["votes"] = t.Votes
	}
	if t.Franchise != "" {
		var others []map[string]any
		for _, o := range s.p.Titles {
			if o.Franchise == t.Franchise && o.ID != t.ID {
				others = append(others, map[string]any{"id": o.ID, "title": o.Title, "year": o.Year, "state": s.stateOf(o)})
			}
		}
		slices.SortStableFunc(others, func(a, b map[string]any) int {
			return cmp.Or(cmp.Compare(a["year"].(int32), b["year"].(int32)), strings.Compare(a["id"].(string), b["id"].(string)))
		})
		if len(others) > 12 {
			others = others[:12]
		}
		m["franchise"] = map[string]any{"name": t.Franchise, "titles": others}
	}
	people := map[string]any{}
	if len(t.Directors) > 0 {
		people["directors"] = t.Directors
	}
	if len(t.Cast) > 0 {
		people["cast"] = t.Cast
	}
	if len(people) > 0 {
		m["people"] = people
	}
	put("similar", t.Similar[:min(len(t.Similar), 10)])
	if t.Kind == recommend.KindSeries {
		put("status", t.Status)
		if t.Seasons > 0 {
			m["seasons"] = t.Seasons
		}
		if t.Episodes > 0 {
			m["episodes"] = t.Episodes
		}
	}
	if t.OnServer {
		srv := map[string]any{"section": t.Section}
		if !t.AddedAt.IsZero() {
			srv["addedAt"] = day(t.AddedAt)
		}
		if t.Resolution != "" {
			srv["resolution"] = t.Resolution
		}
		if len(t.Audio) > 0 {
			srv["audio"] = t.Audio
		}
		if len(t.Subtitles) > 0 {
			srv["subtitles"] = t.Subtitles
		}
		m["server"] = srv
	}
	you := map[string]any{"state": s.stateOf(t), "onShelf": s.onShelf(t.ID)}
	if e, ok := s.p.Signals.Entry(t.ID); ok && e.Touched() {
		you["plays"] = e.Plays
		you["lastAt"] = day(e.LastAt)
		if e.Progress > 0 {
			you["progress"] = float64(e.Progress) / 1000
		}
		if e.Rated {
			you["rating"] = e.Rating
			you["ratedAt"] = day(e.RatedAt)
		}
		if t.Kind == recommend.KindSeries {
			you["episodesWatched"] = e.Episodes
		}
	}
	if w, ok := s.p.Taste.Weight(t.ID); ok && w.Class != "" {
		you["class"] = string(w.Class)
	}
	m["you"] = you
	return m
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "..."
}

// onShelf says a row of the person's holds the title.
func (s *Server) onShelf(id string) bool {
	for _, rows := range s.p.Memory.Rows {
		for _, picks := range rows {
			if slices.ContainsFunc(picks, func(p memory.Pick) bool { return p.ID == id }) {
				return true
			}
		}
	}
	return false
}

func (s *Server) itemHandler() func(context.Context, *url.URL) (string, string, error) {
	return func(ctx context.Context, u *url.URL) (string, string, error) {
		id := pathPart(u)
		t, err := s.title(ctx, id)
		if err != nil {
			return "", "", err
		}
		b, err := json.Marshal(s.item(t))
		return string(b), "application/json", err
	}
}

// declared finds a recommended collection by name or uid.
func (s *Server) declared(name string) (recommend.Declared, bool) {
	for _, d := range s.p.Declared {
		if d.Name == name || d.UID == name {
			return d, true
		}
	}
	return recommend.Declared{}, false
}

func (s *Server) shelfHandler(_ context.Context, u *url.URL) (string, string, error) {
	d, ok := s.declared(pathPart(u))
	if !ok {
		return "", "", advise("No shelf %q. The shelves are: %s.", pathPart(u), s.shelfNames())
	}
	return s.shelfText(d), "text/plain", nil
}

func (s *Server) shelfNames() string {
	var names []string
	for _, d := range s.p.Declared {
		names = append(names, d.Name)
	}
	return strings.Join(names, ", ")
}

// shelfText is a collection's Top picks with their reasons, what became of
// earlier picks, the passed-over titles and the titles the family's other
// rows hold (§6.2).
func (s *Server) shelfText(d recommend.Declared) string {
	rows := s.p.Memory.Rows[d.UID]
	var b strings.Builder
	fmt.Fprintf(&b, "Shelf %s (%s, %s, at most %d titles)\n", d.Name, d.Kind, d.Section, d.Limit)
	picks := rows["top"]
	if len(picks) == 0 {
		b.WriteString("Top picks is empty.\n")
	} else {
		b.WriteString("Top picks as it stands:\n")
		for i, p := range picks {
			fmt.Fprintf(&b, "%d. %s %s", i+1, p.ID, s.name(p.ID))
			if p.Reason != "" {
				b.WriteString(" — " + p.Reason)
			}
			b.WriteString(" (since " + day(p.AddedAt) + ")\n")
		}
	}
	var did []string
	for key, ps := range rows {
		for _, p := range ps {
			e, ok := s.p.Signals.Entry(p.ID)
			if !ok || !e.Touched() {
				continue
			}
			t, _ := s.byID[p.ID]
			line := fmt.Sprintf("%s %s (row %s): %s", p.ID, s.name(p.ID), key, strings.TrimPrefix(s.stateOf(withServer(t)), "on the server, "))
			did = append(did, line)
		}
	}
	slices.Sort(did)
	if len(did) > 0 {
		b.WriteString("What became of earlier picks:\n  " + strings.Join(did, "\n  ") + "\n")
	}
	if len(s.p.Memory.Passed) > 0 {
		b.WriteString("Passed over:\n")
		for _, p := range s.p.Memory.Passed {
			fmt.Fprintf(&b, "  %s %s — %s (%s)\n", p.ID, s.name(p.ID), p.Why, day(p.At))
		}
	}
	var other []string
	for key, ps := range rows {
		if key == "top" || len(ps) == 0 {
			continue
		}
		ids := make([]string, len(ps))
		for i, p := range ps {
			ids[i] = p.ID
		}
		other = append(other, key+": "+strings.Join(ids, ", "))
	}
	slices.Sort(other)
	if len(other) > 0 && d.Rows > 1 {
		b.WriteString("Other rows of the family hold:\n  " + strings.Join(other, "\n  ") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// withServer reads t as one the server holds, so its state says what they
// did with it.
func withServer(t recommend.Title) recommend.Title {
	t.OnServer = true
	return t
}

func (s *Server) poolHandler(_ context.Context, u *url.URL) (string, string, error) {
	id := pathPart(u)
	for _, kind := range recommend.Kinds {
		for _, sec := range s.sections[kind] {
			for _, p := range s.p.Taste.Pools(sec, kind) {
				if p.ID == id {
					return s.poolText(p), "text/plain", nil
				}
			}
		}
	}
	return "", "", advise("No pool %q. Read clustarr://me/pools for the pools' ids.", id)
}

// poolText is a pool in full: members by role, floor, ethos, panels' picks
// and each seed's nearest neighbours.
func (s *Server) poolText(p recommend.Pool) string {
	var b strings.Builder
	b.WriteString(s.poolHead(p))
	fmt.Fprintf(&b, "\n  floor %.2f", p.Floor)
	b.WriteString("\n  members:")
	for _, m := range p.Members {
		role := string(m.Role)
		if role == "" {
			role = "member"
		}
		fmt.Fprintf(&b, "\n    %s %s (%s, share %.2f)", m.ID, s.name(m.ID), role, m.Share)
	}
	for _, d := range s.p.Declared {
		for key, picks := range s.p.Memory.Rows[d.UID] {
			if key != "pool-"+p.ID && !slices.ContainsFunc(p.Seeds(), func(sd string) bool { return key == "seed-"+sd }) {
				continue
			}
			fmt.Fprintf(&b, "\n  panel %s:", key)
			for _, pk := range picks {
				fmt.Fprintf(&b, "\n    %s %s — %s", pk.ID, s.name(pk.ID), pk.Reason)
			}
		}
	}
	cands := s.p.Taste.Candidates(p.Section, p.Kind)
	for _, seed := range p.Seeds() {
		type near struct {
			id string
			l  float64
		}
		var ns []near
		for _, c := range cands {
			ns = append(ns, near{c, s.p.Taste.Likeness(seed, c)})
		}
		slices.SortStableFunc(ns, func(a, b near) int { return cmp.Or(cmp.Compare(b.l, a.l), strings.Compare(a.id, b.id)) })
		var names []string
		for _, n := range ns[:min(len(ns), 6)] {
			names = append(names, fmt.Sprintf("%s %s (%.2f)", n.id, s.name(n.id), n.l))
		}
		if len(names) > 0 {
			fmt.Fprintf(&b, "\n  nearest to %s: %s", s.name(seed), strings.Join(names, "; "))
		}
	}
	return b.String()
}

func (s *Server) windowHandler(_ context.Context, u *url.URL) (string, string, error) {
	segs := strings.Split(strings.Trim(u.Host+u.Path, "/"), "/")
	if len(segs) < 3 {
		return "", "", mcp.ResourceNotFoundError(u.String())
	}
	d, ok := s.declared(segs[2])
	if !ok {
		return "", "", advise("No shelf %q. The shelves are: %s.", segs[2], s.shelfNames())
	}
	size, _ := strconv.Atoi(u.Query().Get("size"))
	return s.windowText(d, size), "text/plain", nil
}

// windowText is Top picks' window for d, as candidate lines. Every title in
// it joins the set the answer may name.
func (s *Server) windowText(d recommend.Declared, size int) string {
	w := window.Top(s.p.Taste, d.Section, d.Kind, size, s.p.Memory.IsPassed)
	if len(w.Entries) == 0 {
		return "The window is empty: nothing unwatched in " + d.Section + " fits."
	}
	var lines []string
	if w.Thin {
		lines = append(lines, "The evidence is thin: they have fewer than five weighted titles. Favour breadth; the candidates are the library's best-rated and newest.")
	}
	for _, e := range w.Entries {
		t, ok := s.byID[e.ID]
		if !ok {
			if t, ok = s.p.Taste.Title(e.ID); !ok {
				continue
			}
		}
		s.shown.Add(e.ID, "window")
		lines = append(lines, window.Line(t, e, window.Note(e)))
	}
	return strings.Join(lines, "\n")
}

// advice is an answer that says what to do next (§6.4): its text is the
// model's, so it begins with a capital and ends with a full stop.
type advice string

func (a advice) Error() string { return string(a) }

func advise(format string, args ...any) error { return advice(fmt.Sprintf(format, args...)) }

// rowsText is the rows the near ask orders: for each, its key, its title and
// how many titles it may hold, then its candidates as window lines (§5.10).
// Up next also names the recent titles a pick may follow.
func (s *Server) rowsText(context.Context) (string, error) {
	if len(s.p.Near) == 0 {
		return "No rows to order.", nil
	}
	var b strings.Builder
	for _, row := range s.p.Near {
		switch row.Kind {
		case recommend.RowNext:
			fmt.Fprintf(&b, "Row next: %s. Every title follows one recent title; name it in after.\n", row.Title)
			var recent []string
			for _, id := range s.p.Recent {
				recent = append(recent, id+" "+s.name(id))
			}
			if len(recent) > 0 {
				b.WriteString("Recent titles: " + strings.Join(recent, "; ") + ".\n")
			}
		case recommend.RowSeed:
			fmt.Fprintf(&b, "Row %s: %s (seed %s).\n", row.Key, row.Title, row.Seed)
		default:
			fmt.Fprintf(&b, "Row %s: %s (pool %s).\n", row.Key, row.Title, row.Pool)
		}
		for _, p := range row.Picks {
			id := recommend.TitleID(p.Kind, p.TmdbID)
			t, ok := s.byID[id]
			if !ok {
				if t, ok = s.p.Taste.Title(id); !ok {
					continue
				}
			}
			s.shown.Add(id, "rows")
			e := s.entryOf(t)
			b.WriteString(window.Line(t, e, window.Note(e)) + "\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String()), nil
}
