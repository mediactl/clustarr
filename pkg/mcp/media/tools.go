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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// The tools' names.
const (
	ToolSimilar   = "similar_titles"
	ToolSearchLib = "search_library"
	ToolSearch    = "search_titles"
	ToolGet       = "get_titles"
	ToolHistory   = "watch_history"
)

// Tool result sizes (§6.4): 10 rows by default and 25 at most.
const (
	DefaultLimit = 10
	MaxLimit     = 25
	// MaxGet is how many titles get_titles reads in full.
	MaxGet = 5
)

// ---- schema helpers: flat arguments, closed lists, at most two required ----

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

func flag(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

func enum(desc string, vals ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": vals}
}

func list(desc string, items map[string]any, limit int) map[string]any {
	m := map[string]any{"type": "array", "description": desc, "items": items}
	if limit > 0 {
		m["maxItems"] = limit
	}
	return m
}

func object(required []string, props map[string]any) map[string]any {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

var kinds = []string{string(recommend.KindMovie), string(recommend.KindSeries)}

// outputSchema is every tool's structured answer (§6.3).
func outputSchema() map[string]any {
	row := object(nil, map[string]any{
		"id": str("the title's id"), "kind": str("movie or series"), "title": str("name"),
		"year": num("year"), "genres": list("genres", str(""), 0), "runtime": num("minutes"),
		"certification": str("certification"), "rating": map[string]any{"type": "number"},
		"keywords": list("keywords", str(""), 0),
		"score":    map[string]any{"type": "number"}, "confidence": map[string]any{"type": "number"},
		"pool": str("the pool it fits best"), "state": str("where the title is and what they did with it"),
		"onServer": flag("on the server"), "fit": fitSchema(),
	})
	return object([]string{"rows", "total", "shown"}, map[string]any{
		"rows":         map[string]any{"type": "array", "items": row},
		"total":        num("matches"),
		"shown":        num("rows in this answer"),
		"alreadyShown": num("matches left out because they were shown this turn"),
		"new":          num("rows not shown before this turn's call"),
		"note":         str("what to do next"),
	})
}

func (s *Server) addTools() {
	yes := true
	local := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	open := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &yes}
	out := outputSchema()

	add := func(name, desc string, ann *mcp.ToolAnnotations, in map[string]any, h func(context.Context, json.RawMessage) *mcp.CallToolResult) {
		s.MCP.AddTool(&mcp.Tool{Name: name, Description: desc, Annotations: ann, InputSchema: in, OutputSchema: out},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return h(ctx, req.Params.Arguments), nil
			})
	}
	add(ToolSimilar,
		"TMDB's recommendations for one title: what viewers of it also watched. Call it on a loved title whose kind of thing the window lacks. Do not call it to check whether a title is on the server: every row already says.",
		open, object([]string{"id"}, map[string]any{
			"id":    str("a title's id, like m603 or s1396"),
			"limit": num("rows to return, 1 to 25; 10 if left out"),
		}), s.similar)
	add(ToolSearchLib,
		"Find titles on their server by trait, or by likeness to titles you name. Call it when a part of their taste has nothing in the window. Unwatched titles only unless state says otherwise. Do not call it for a title you have the name of: use search_titles.",
		local, object([]string{"kind"}, map[string]any{
			"kind":        enum("movie or series", kinds...),
			"query":       str("words from the title, summary, people or keywords"),
			"like":        list("ids of titles to be like", str("a title id"), 5),
			"unlike":      list("ids of titles to be unlike", str("a title id"), 5),
			"genres":      list("genres, all of which must match", map[string]any{"type": "string", "enum": s.genres}, 4),
			"keywords":    list("words that must appear in its keywords, genres or summary", str("a word"), 4),
			"year_from":   num("earliest year"),
			"year_to":     num("latest year"),
			"max_runtime": num("longest, in minutes"),
			"language":    str("original language code, like en or ja"),
			"state":       enum("unwatched (the default), watched or any", "unwatched", "watched", "any"),
			"sort":        enum("relevance (the default), score, rating, newest or year", "relevance", "score", "rating", "newest", "year"),
			"limit":       num("rows to return, 1 to 25; 10 if left out"),
		}), s.searchLibrary)
	add(ToolSearch,
		"Find a title by name, on the server or not. Call it when you have a particular title in mind. Do not call it to browse by trait: use search_library.",
		open, object([]string{"kind", "query"}, map[string]any{
			"kind":  enum("movie or series", kinds...),
			"query": str("the title's name"),
			"year":  num("its year, if you know it"),
		}), s.searchTitles)
	add(ToolGet,
		"Read up to five titles in full: summary, people, franchise, what the server holds and what they did with it. Call it before you recommend a title you know only by its name and year. Do not call it for a title already described above.",
		open, object([]string{"ids"}, map[string]any{
			"ids": list("ids of the titles", str("a title id"), MaxGet),
		}), s.getTitles)
	s.addFit(add, local)
	add(ToolHistory,
		"Look through their older plays and ratings, beyond the ledger. Call it to see what they did around a time or what they rated. Do not call it for what the ledger or the activity above already lists.",
		local, object(nil, map[string]any{
			"query":      str("words from a title's name"),
			"since":      str("earliest date, YYYY-MM-DD"),
			"until":      str("latest date, YYYY-MM-DD"),
			"rated_only": flag("only titles they rated"),
			"sort":       enum("newest (the default), oldest or rating", "newest", "oldest", "rating"),
			"limit":      num("rows to return, 1 to 25; 10 if left out"),
		}), s.watchHistory)
}

// ---- results ----

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// problem is an answer that says what to do next (§6.4): a tool error, as
// text, never a protocol error.
func problem(format string, a ...any) *mcp.CallToolResult {
	r := textResult(fmt.Sprintf(format, a...))
	r.IsError = true
	return r
}

func clampLimit(n int) int {
	switch {
	case n <= 0:
		return DefaultLimit
	case n > MaxLimit:
		return MaxLimit
	}
	return n
}

type answer struct {
	Rows         []Row  `json:"rows"`
	Total        int    `json:"total"`
	Shown        int    `json:"shown"`
	AlreadyShown int    `json:"alreadyShown,omitempty"`
	New          int    `json:"new"`
	Note         string `json:"note,omitempty"`
}

// present is the answer to a call that found titles in order: the first
// limit of them that this turn has not shown, as rows, lines and links.
// steer says what to try when nothing matched; more what to narrow by.
func (s *Server) present(tool string, titles []recommend.Title, limit int, steer, more string) *mcp.CallToolResult {
	a := answer{Total: len(titles)}
	var lines []string
	var links []mcp.Content
	for _, t := range titles {
		if s.shown.Has(t.ID) {
			a.AlreadyShown++
			continue
		}
		if len(a.Rows) >= limit {
			continue
		}
		row, line := s.rowOf(t)
		a.Rows = append(a.Rows, row)
		lines = append(lines, line)
		links = append(links, &mcp.ResourceLink{URI: uriOf(t), Name: t.ID, Title: t.Title, MIMEType: "application/json"})
		if s.shown.Add(t.ID, tool) {
			a.New++
		}
	}
	a.Shown = len(a.Rows)
	var b strings.Builder
	switch a.Total {
	case 0:
		a.Note = steer
		b.WriteString(steer)
	default:
		b.WriteString(strings.Join(lines, "\n"))
		var tail []string
		if a.AlreadyShown > 0 {
			tail = append(tail, fmt.Sprintf("%d already shown.", a.AlreadyShown))
		}
		if rest := a.Total - a.AlreadyShown - a.Shown; rest > 0 {
			tail = append(tail, fmt.Sprintf("%d more. %s", rest, more))
		}
		if a.Shown == 0 && a.AlreadyShown > 0 {
			tail = append(tail, "Nothing new here.")
		}
		a.Note = strings.Join(tail, " ")
		if a.Note != "" {
			b.WriteString("\n" + a.Note)
		}
	}
	r := textResult(b.String())
	r.Content = append(r.Content, links...)
	r.StructuredContent = a
	return r
}

func decode(raw json.RawMessage, v any) *mcp.CallToolResult {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return problem("The arguments did not read: %v. Send each as the tool describes it.", err)
	}
	return nil
}

// ---- similar_titles ----

type similarArgs struct {
	ID    string `json:"id"`
	Limit int    `json:"limit"`
}

func (s *Server) similar(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
	var a similarArgs
	if bad := decode(raw, &a); bad != nil {
		return bad
	}
	kind, tmdb, ok := recommend.ParseTitleID(a.ID)
	if !ok {
		return problem("No title %q. Ids look like m603 or s1396; use search_titles to find one.", a.ID)
	}
	var sims []recommend.Title
	var gwErr error
	if s.gw != nil {
		sims, gwErr = s.gw.Similar(ctx, kind, tmdb)
	}
	if len(sims) == 0 {
		// The gateway could not say: the catalog holds the ids a held title
		// lists, and those the server holds read in full.
		if t, ok := s.byID[a.ID]; ok {
			for _, id := range t.Similar {
				if st, ok := s.byID[id]; ok {
					sims = append(sims, st)
				}
			}
		}
	}
	if len(sims) == 0 && gwErr != nil {
		if errors.Is(gwErr, ErrBusy) {
			return textResult("The provider is busy. Try later, or work from the window.")
		}
		return problem("No title %s. Use search_titles to find its id.", a.ID)
	}
	titles := make([]recommend.Title, len(sims))
	for i, t := range sims {
		if full, ok := s.byID[t.ID]; ok {
			t = full
		}
		titles[i] = t
	}
	return s.present(ToolSimilar, titles, clampLimit(a.Limit),
		"The provider lists nothing beside "+a.ID+". Try search_library with like set to it.",
		"Ask for a larger limit, or try search_library with like set to this title.")
}

// ---- search_library ----

type libArgs struct {
	Kind       string   `json:"kind"`
	Query      string   `json:"query"`
	Like       []string `json:"like"`
	Unlike     []string `json:"unlike"`
	Genres     []string `json:"genres"`
	Keywords   []string `json:"keywords"`
	YearFrom   int32    `json:"year_from"`
	YearTo     int32    `json:"year_to"`
	MaxRuntime int32    `json:"max_runtime"`
	Language   string   `json:"language"`
	State      string   `json:"state"`
	Sort       string   `json:"sort"`
	Limit      int      `json:"limit"`
}

func kindOf(s string) (recommend.Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "movie", "movies", "film":
		return recommend.KindMovie, true
	case "series", "show", "tv":
		return recommend.KindSeries, true
	}
	return "", false
}

// haystack is the text a query and a keyword look through.
func haystack(t recommend.Title) string {
	return strings.ToLower(strings.Join([]string{
		t.Title, t.Summary, t.Tagline, strings.Join(t.Keywords, " "), strings.Join(t.Genres, " "),
		strings.Join(t.Directors, " "), strings.Join(t.Cast, " "), t.Franchise,
	}, " "))
}

func (s *Server) searchLibrary(_ context.Context, raw json.RawMessage) *mcp.CallToolResult {
	var a libArgs
	if bad := decode(raw, &a); bad != nil {
		return bad
	}
	kind, ok := kindOf(a.Kind)
	if !ok {
		return problem("Unknown kind %q. Use movie or series.", a.Kind)
	}
	if a.State == "" {
		a.State = "unwatched"
	}
	if !slices.Contains([]string{"unwatched", "watched", "any"}, a.State) {
		return problem("Unknown state %q. Use unwatched, watched or any.", a.State)
	}
	if a.Sort == "" {
		a.Sort = "relevance"
	}
	if !slices.Contains([]string{"relevance", "score", "rating", "newest", "year"}, a.Sort) {
		return problem("Unknown sort %q. Use relevance, score, rating, newest or year.", a.Sort)
	}
	for _, id := range slices.Concat(a.Like, a.Unlike) {
		if _, ok := s.byID[id]; !ok {
			if _, ok := s.p.Taste.Title(id); !ok {
				return problem("No title %s to compare with. Use search_titles to find its id.", id)
			}
		}
	}

	// The pool of titles the state names.
	var ids []string
	switch a.State {
	case "unwatched":
		for _, sec := range s.sections[kind] {
			ids = append(ids, s.p.Taste.Candidates(sec, kind)...)
		}
	default:
		for _, t := range s.p.Titles {
			if t.Kind != kind {
				continue
			}
			e, touched := s.p.Signals.Entry(t.ID)
			if a.State == "any" || (touched && e.Watched()) {
				ids = append(ids, t.ID)
			}
		}
	}
	tokens := strings.Fields(strings.ToLower(a.Query))
	type hit struct {
		t recommend.Title
		k float64
	}
	var hits []hit
	placed := s.placed(a)
	for _, id := range ids {
		t, ok := s.byID[id]
		if !ok {
			if t, ok = s.p.Taste.Title(id); !ok {
				continue
			}
		}
		if (a.YearFrom > 0 && t.Year < a.YearFrom) || (a.YearTo > 0 && t.Year > a.YearTo) ||
			(a.MaxRuntime > 0 && t.Runtime > a.MaxRuntime) ||
			(a.Language != "" && !strings.EqualFold(t.Language, a.Language)) {
			continue
		}
		hay := haystack(t)
		if !hasAllGenres(t, a.Genres) {
			continue
		}
		if !hasAll(hay, a.Keywords) || !hasAll(hay, tokens) {
			continue
		}
		k := s.relevance(t, a)
		// A likeness is at most 1 either way, so what the model places
		// beside the titles named comes first, and what it places beside
		// those to be unlike comes last.
		switch n := placed[t.ID]; {
		case n > 0:
			k = 2 + n
		case n < 0:
			k = -2 + n
		}
		hits = append(hits, hit{t: t, k: k})
	}
	order(hits, a.Sort, func(id string) float64 { return s.p.Taste.Score(id).Steadied }, func(h hit) recommend.Title { return h.t }, func(h hit) float64 { return h.k })
	titles := make([]recommend.Title, len(hits))
	for i, h := range hits {
		titles[i] = h.t
	}
	return s.present(ToolSearchLib, titles, clampLimit(a.Limit), s.nothingMatched(a), "Narrow by year, runtime or a keyword.")
}

func hasAll(hay string, words []string) bool {
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" && !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

func hasAllGenres(t recommend.Title, genres []string) bool {
	for _, g := range genres {
		if !slices.ContainsFunc(t.Genres, func(x string) bool { return strings.EqualFold(x, g) }) {
			return false
		}
	}
	return true
}

// nothingMatched says what to loosen (§6.4).
func (s *Server) nothingMatched(a libArgs) string {
	var tried []string
	if len(a.Genres) > 0 {
		tried = append(tried, "genres")
	}
	if len(a.Keywords) > 0 {
		tried = append(tried, "keywords")
	}
	if a.Query != "" {
		tried = append(tried, "query")
	}
	if a.YearFrom > 0 || a.YearTo > 0 {
		tried = append(tried, "years")
	}
	if a.MaxRuntime > 0 {
		tried = append(tried, "max_runtime")
	}
	if a.Language != "" {
		tried = append(tried, "language")
	}
	msg := fmt.Sprintf("Nothing %s matches.", a.State)
	if a.State == "any" {
		msg = "Nothing matches."
	}
	switch {
	case len(tried) > 1:
		return msg + " You asked for " + strings.Join(tried, " and ") + " together; try one."
	case len(tried) == 1:
		return msg + " Loosen " + tried[0] + ", or set state to any."
	}
	return msg + " Set state to any."
}

// relevance is how well a title answers the call: its fit to the titles
// taken together and away from the unlike set (§5.4's measure, in the
// model's hands), else a query's words, else the person's score.
func (s *Server) relevance(t recommend.Title, a libArgs) float64 {
	if len(a.Like) > 0 || len(a.Unlike) > 0 {
		var v float64
		for _, id := range a.Like {
			v += s.p.Taste.Likeness(t.ID, id) / float64(len(a.Like))
		}
		for _, id := range a.Unlike {
			v -= s.p.Taste.Likeness(t.ID, id) / float64(len(a.Unlike))
		}
		return v
	}
	if a.Query != "" {
		return float64(strings.Count(haystack(t), strings.ToLower(strings.Fields(a.Query)[0])))
	}
	return s.p.Taste.Score(t.ID).Steadied
}

// placed is where the library's model puts titles beside those the search is
// to be like, and unlike: for each, the sum over the named titles of one over
// 60 plus its place beside that one, shared among them, less the same for the
// unlike. A title beside none, and every title with no model, is not in it and
// is ordered by likeness alone.
func (s *Server) placed(a libArgs) map[string]float64 {
	out := map[string]float64{}
	if s.p.Beside == nil {
		return out
	}
	add := func(ids []string, sign float64) {
		for _, id := range ids {
			for place, other := range s.p.Beside(id) {
				out[other] += sign / float64(len(ids)) / float64(source.DefaultRankOffset+place+1)
			}
		}
	}
	add(a.Like, 1)
	add(a.Unlike, -1)
	return out
}

// order sorts xs by the person's choice; ties are by id.
func order[T any](xs []T, by string, steadied func(string) float64, title func(T) recommend.Title, rel func(T) float64) {
	slices.SortStableFunc(xs, func(a, b T) int {
		ta, tb := title(a), title(b)
		var c int
		switch by {
		case "score":
			c = cmp.Compare(steadied(tb.ID), steadied(ta.ID))
		case "rating":
			c = cmp.Compare(tb.Rating, ta.Rating)
		case "newest":
			c = tb.AddedAt.Compare(ta.AddedAt)
		case "year":
			c = cmp.Compare(tb.Year, ta.Year)
		default:
			c = cmp.Compare(rel(b), rel(a))
		}
		return cmp.Or(c, strings.Compare(ta.ID, tb.ID))
	})
}

// ---- search_titles ----

type searchArgs struct {
	Kind  string `json:"kind"`
	Query string `json:"query"`
	Year  int32  `json:"year"`
}

func (s *Server) searchTitles(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
	var a searchArgs
	if bad := decode(raw, &a); bad != nil {
		return bad
	}
	kind, ok := kindOf(a.Kind)
	if !ok {
		return problem("Unknown kind %q. Use movie or series.", a.Kind)
	}
	q := strings.TrimSpace(a.Query)
	if q == "" {
		return problem("Give the title's name as query.")
	}
	var titles []recommend.Title
	seen := map[string]bool{}
	add := func(t recommend.Title) {
		if seen[t.ID] {
			return
		}
		seen[t.ID] = true
		if full, ok := s.byID[t.ID]; ok {
			t = full
		}
		titles = append(titles, t)
	}
	// The library's own first, by name.
	lq := strings.ToLower(q)
	for _, t := range s.p.Titles {
		if t.Kind == kind && strings.Contains(strings.ToLower(t.Title), lq) && (a.Year == 0 || t.Year == a.Year) {
			add(t)
		}
	}
	slices.SortStableFunc(titles, func(x, y recommend.Title) int { return cmp.Compare(x.Title, y.Title) })
	var busy bool
	if s.gw != nil {
		hits, err := s.gw.Search(ctx, kind, q, a.Year)
		if err != nil {
			busy = true
		}
		for _, h := range hits {
			add(h)
		}
	}
	r := s.present(ToolSearch, titles, MaxLimit, "No title is called "+q+". Try another spelling, or drop the year.", "Add the year to narrow it.")
	if busy {
		if t, ok := r.Content[0].(*mcp.TextContent); ok {
			t.Text += "\nThe provider could not be asked just now; these are the server's own matches. Try later for titles it lacks."
		}
	}
	return r
}

// ---- get_titles ----

type getArgs struct {
	IDs []string `json:"ids"`
}

func (s *Server) getTitles(ctx context.Context, raw json.RawMessage) *mcp.CallToolResult {
	var a getArgs
	if bad := decode(raw, &a); bad != nil {
		return bad
	}
	if len(a.IDs) == 0 {
		return problem("Give the ids of up to %d titles.", MaxGet)
	}
	if len(a.IDs) > MaxGet {
		a.IDs = a.IDs[:MaxGet]
	}
	ans := answer{Total: len(a.IDs)}
	var texts []string
	var links []mcp.Content
	var failed []string
	for _, id := range a.IDs {
		t, err := s.title(ctx, id)
		if err != nil {
			if errors.Is(err, ErrBusy) {
				failed = append(failed, id+": the provider is busy, try later")
			} else if ad := advice(""); errors.As(err, &ad) {
				failed = append(failed, ad.Error())
			} else {
				failed = append(failed, id+": the provider has no such title.")
			}
			continue
		}
		row, _ := s.rowOf(t)
		ans.Rows = append(ans.Rows, row)
		s.shown.MarkRead(t.ID)
		if s.shown.Add(t.ID, ToolGet) {
			ans.New++
		}
		b, _ := json.Marshal(s.item(t))
		texts = append(texts, string(b))
		links = append(links, &mcp.ResourceLink{URI: uriOf(t), Name: t.ID, Title: t.Title, MIMEType: "application/json"})
	}
	ans.Shown = len(ans.Rows)
	if len(failed) > 0 {
		ans.Note = strings.Join(failed, " ")
		texts = append(texts, ans.Note)
	}
	r := textResult(strings.Join(texts, "\n"))
	r.Content = append(r.Content, links...)
	r.StructuredContent = ans
	r.IsError = ans.Shown == 0
	return r
}

// ---- watch_history ----

type historyArgs struct {
	Query     string `json:"query"`
	Since     string `json:"since"`
	Until     string `json:"until"`
	RatedOnly bool   `json:"rated_only"`
	Sort      string `json:"sort"`
	Limit     int    `json:"limit"`
}

func parseDay(s string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, strings.TrimSpace(s))
	return t, err == nil
}

func (s *Server) watchHistory(_ context.Context, raw json.RawMessage) *mcp.CallToolResult {
	var a historyArgs
	if bad := decode(raw, &a); bad != nil {
		return bad
	}
	var since, until time.Time
	var ok bool
	if a.Since != "" {
		if since, ok = parseDay(a.Since); !ok {
			return problem("since %q is not a date. Use YYYY-MM-DD.", a.Since)
		}
	}
	if a.Until != "" {
		if until, ok = parseDay(a.Until); !ok {
			return problem("until %q is not a date. Use YYYY-MM-DD.", a.Until)
		}
		until = until.Add(24 * time.Hour)
	}
	if a.Sort == "" {
		a.Sort = "newest"
	}
	if !slices.Contains([]string{"newest", "oldest", "rating"}, a.Sort) {
		return problem("Unknown sort %q. Use newest, oldest or rating.", a.Sort)
	}
	q := strings.ToLower(strings.TrimSpace(a.Query))
	type seen struct {
		t  recommend.Title
		at time.Time
		r  int32
	}
	var hits []seen
	for _, e := range s.p.Signals.Entries {
		if !e.Touched() || (a.RatedOnly && !e.Rated) {
			continue
		}
		at := e.LastAt
		if e.RatedAt.After(at) {
			at = e.RatedAt
		}
		if (!since.IsZero() && at.Before(since)) || (!until.IsZero() && at.After(until)) {
			continue
		}
		t, found := s.byID[e.ID]
		if !found {
			t = recommend.Title{ID: e.ID, Kind: e.Kind, TmdbID: e.TmdbID, Title: e.Title, Year: e.Year}
		}
		if q != "" && !strings.Contains(strings.ToLower(t.Title), q) {
			continue
		}
		hits = append(hits, seen{t, at, e.Rating})
	}
	slices.SortStableFunc(hits, func(x, y seen) int {
		var c int
		switch a.Sort {
		case "oldest":
			c = x.at.Compare(y.at)
		case "rating":
			c = cmp.Compare(y.r, x.r)
		default:
			c = y.at.Compare(x.at)
		}
		return cmp.Or(c, strings.Compare(x.t.ID, y.t.ID))
	})
	titles := make([]recommend.Title, len(hits))
	for i, h := range hits {
		titles[i] = h.t
	}
	return s.present(ToolHistory, titles, clampLimit(a.Limit),
		"Nothing in their history matches. Loosen the dates or the words.", "Narrow by date, or ask for rated_only.")
}
