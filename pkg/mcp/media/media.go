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
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// ServerName and ServerVersion identify the server to a client.
const (
	ServerName    = "clustarr-media"
	ServerVersion = "1"
)

// The URIs of the resources (§6.2). A connection is bound to one person, so
// no address names an account.
const (
	URILedger = "clustarr://me/ledger"
	// URIProfile is what was declared about the person, as one
	// paragraph, or that they declared nothing.
	URIProfile  = "clustarr://me/profile"
	URIPools    = "clustarr://me/pools"
	URIDislikes = "clustarr://me/dislikes"
	URIActivity = "clustarr://me/activity"
	URINotes    = "clustarr://me/notes"
	URIRatings  = "clustarr://me/ratings"
	URIHabits   = "clustarr://me/habits"
	URIArrivals = "clustarr://library/arrivals"
	URIOverview = "clustarr://library/overview"
	// URIRows is the rows the near ask orders (§7.3): each row's
	// candidates as window lines.
	URIRows = "clustarr://me/rows"
	// URIFar is the sources the far ask answers (§5.8): each with its seeds
	// and its complement candidates.
	URIFar = "clustarr://me/far"
)

// Person is everything the server reads of the one person it is bound to.
// The harness builds it from the profile, the memory record and the
// catalog, once per turn.
type Person struct {
	Taste   recommend.Taste
	Signals signals.Record
	Memory  memory.Record
	// Titles is every title on the server the person can play.
	Titles []recommend.Title
	// Ledger is the §4.5 text laid out by pool, Habits §4.6's, Dislikes
	// the dislikes with what each resembles. An empty one reads as none
	// yet.
	Ledger, Habits, Dislikes string
	// Near are the rows the near ask orders, formed with no model, each
	// with the titles it holds; Recent are the recent titles Up next is
	// for. Both are empty on an ask that is not near.
	Near   []recommend.Row
	Recent []string
	// Far are the sources the far ask answers, formed with no model; empty
	// on an ask that is not far.
	Far []recommend.FarSource
	// Beside are the titles beside a title in the model of its library,
	// nearest first; nil, or none for a title, where there is no model.
	// search_library orders what is like a title by it.
	Beside func(id string) []string
	// Declared are the recommended collections that name the person.
	Declared []recommend.Declared
}

// Shown is what a turn has put in front of the model: its window and every
// row a tool returned. It is the set the answer may name (§7.3), and it
// keeps "nothing is shown twice" (§6.4). Safe for concurrent use.
type Shown struct {
	mu  sync.Mutex
	ids map[string]string
	ord []string
	// read are the titles get_titles gave in full, whose people the model
	// was shown (§7.3 step 4).
	read map[string]bool
}

// MarkRead notes that the model was given id in full.
func (s *Shown) MarkRead(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read == nil {
		s.read = map[string]bool{}
	}
	s.read[id] = true
}

// WasRead says the model was given id in full by get_titles.
func (s *Shown) WasRead(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read[id]
}

// Add notes id as shown first by source ("window", or a tool's name) and
// says whether it is new this turn.
func (s *Shown) Add(id, source string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = map[string]string{}
	}
	if _, ok := s.ids[id]; ok {
		return false
	}
	s.ids[id] = source
	s.ord = append(s.ord, id)
	return true
}

// Has says id was shown this turn.
func (s *Shown) Has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[id]
	return ok
}

// Source is where id was first shown; "" for never.
func (s *Shown) Source(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ids[id]
}

// IDs are the titles shown, in the order they were.
func (s *Shown) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ord)
}

// Options make a Server.
type Options struct {
	Person  Person
	Gateway Gateway
	// Shown, when set, is the turn's set; the server adds what it shows.
	Shown *Shown
	Now   func() time.Time
}

// Server is clustarr-media for one person.
type Server struct {
	// MCP is the SDK's server, which the harness connects over the
	// SDK's in-memory transport.
	MCP *mcp.Server

	p     Person
	gw    Gateway
	shown *Shown
	now   func() time.Time

	genres   []string
	byID     map[string]recommend.Title
	sections map[recommend.Kind][]string

	// df is each keyword's count among the person's titles, worked out
	// once for fit_titles' ethos overlap.
	dfOnce sync.Once
	df     map[string]int
}

// New makes the server: its resources, six tools, its instructions and the
// prompt recommend_shelf. Nothing in it writes (§6.6).
func New(o Options) *Server {
	s := &Server{p: o.Person, gw: o.Gateway, shown: o.Shown, now: o.Now}
	if s.now == nil {
		s.now = time.Now
	}
	if s.shown == nil {
		s.shown = &Shown{}
	}
	s.index()
	s.MCP = mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: ServerVersion}, &mcp.ServerOptions{Instructions: Instructions})
	s.addResources()
	s.addTools()
	s.addPrompts()
	return s
}

// Shown is the turn's set of titles shown.
func (s *Server) Shown() *Shown { return s.shown }

// index reads the person's library once: the titles by id, the genres a
// tool may name, and the sections by kind.
func (s *Server) index() {
	s.byID = map[string]recommend.Title{}
	genres := map[string]bool{}
	s.sections = map[recommend.Kind][]string{}
	for _, t := range s.p.Titles {
		s.byID[t.ID] = t
		for _, g := range t.Genres {
			genres[strings.ToLower(g)] = true
		}
		if t.Section != "" && !slices.Contains(s.sections[t.Kind], t.Section) {
			s.sections[t.Kind] = append(s.sections[t.Kind], t.Section)
		}
	}
	for g := range genres {
		s.genres = append(s.genres, g)
	}
	slices.Sort(s.genres)
	for k := range s.sections {
		slices.Sort(s.sections[k])
	}
}

// title is a title by id: the library's, else the provider's through the
// gateway.
func (s *Server) title(ctx context.Context, id string) (recommend.Title, error) {
	if t, ok := s.byID[id]; ok {
		return t, nil
	}
	if t, ok := s.p.Taste.Title(id); ok {
		return t, nil
	}
	kind, tmdb, ok := recommend.ParseTitleID(id)
	if !ok {
		return recommend.Title{}, advise("No title %s. Ids look like m603 or s1396; use search_titles to find one.", id)
	}
	if s.gw == nil {
		return recommend.Title{}, advise("No title %s on the server.", id)
	}
	t, err := s.gw.Title(ctx, kind, tmdb)
	if err != nil {
		return recommend.Title{}, err
	}
	return t, nil
}

// ---- how a title reads ----

// Row is one title as every tool answers (§6.3): the columns of a candidate
// line, the person's score for it, the pool it fits best and the person's
// state, which always says where the title is.
type Row struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Title         string   `json:"title"`
	Year          int32    `json:"year,omitempty"`
	Genres        []string `json:"genres,omitempty"`
	Runtime       int32    `json:"runtime,omitempty"`
	Certification string   `json:"certification,omitempty"`
	Rating        float64  `json:"rating,omitempty"`
	Keywords      []string `json:"keywords,omitempty"`
	Score         *float64 `json:"score,omitempty"`
	Confidence    *float64 `json:"confidence,omitempty"`
	Pool          string   `json:"pool,omitempty"`
	State         string   `json:"state"`
	OnServer      bool     `json:"onServer"`
	// Fit is fit_titles' reading of the title; no other tool sets it.
	Fit *Fit `json:"fit,omitempty"`
}

// poolsFor are the person's pools a title may fit: those of its section,
// or for a title the server lacks, of the first section holding its kind.
func (s *Server) poolsFor(t recommend.Title) []recommend.Pool {
	section := t.Section
	if section == "" {
		if secs := s.sections[t.Kind]; len(secs) > 0 {
			section = secs[0]
		}
	}
	if section == "" {
		return nil
	}
	return s.p.Taste.Pools(section, t.Kind)
}

// entryOf is the window's reading of a title: score, best pool, nearest.
func (s *Server) entryOf(t recommend.Title) window.Entry {
	return window.EntryOf(s.p.Taste, s.poolsFor(t), t.ID)
}

// stateOf says where a title is and what the person did with it (§6.3):
// "on the server, unwatched", "on the server, watched, rated 9 (loved)",
// "not on the server".
func (s *Server) stateOf(t recommend.Title) string {
	if !t.OnServer {
		return "not on the server"
	}
	e, touched := s.p.Signals.Entry(t.ID)
	out := "on the server, "
	switch {
	case !touched || !e.Touched():
		out += "unwatched"
	case e.Watched():
		out += "watched"
	case e.Progress > 0:
		out += fmt.Sprintf("part way (%d%%)", e.Progress/10)
	case e.Kind == recommend.KindSeries && e.Episodes > 0:
		out += fmt.Sprintf("part way (%d of %d episodes)", e.Episodes, e.Held)
	default:
		out += "unwatched"
	}
	if touched && e.Rated {
		out += fmt.Sprintf(", rated %d", e.Rating)
		if w, ok := s.p.Taste.Weight(t.ID); ok && w.Class != "" {
			out += fmt.Sprintf(" (%s)", w.Class)
		}
	} else if w, ok := s.p.Taste.Weight(t.ID); ok && touched && w.Class == recommend.ClassDropped {
		out += " (dropped)"
	}
	return out
}

// rowOf is a title's row and its text line.
func (s *Server) rowOf(t recommend.Title) (Row, string) {
	e := s.entryOf(t)
	r := Row{
		ID: t.ID, Kind: string(t.Kind), Title: t.Title, Year: t.Year, Genres: t.Genres,
		Runtime: t.Runtime, Certification: t.Certification, Rating: t.Rating,
		Keywords: t.Keywords[:min(len(t.Keywords), 4)], Pool: e.Pool,
		State: s.stateOf(t), OnServer: t.OnServer,
	}
	if e.Confidence > 0 {
		sc, cf := e.Steadied, e.Confidence
		r.Score, r.Confidence = &sc, &cf
	}
	return r, window.Line(t, e, r.State)
}

// uriOf is the resource that holds a title in full.
func uriOf(t recommend.Title) string {
	if t.OnServer {
		return "clustarr://library/" + string(t.Kind) + "/" + t.ID
	}
	return "clustarr://title/" + string(t.Kind) + "/" + t.ID
}
