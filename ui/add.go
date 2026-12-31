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

package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/release"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The comic sources, as a Comic names its own.
const (
	comicSourceComicVine = "comicvine"
	comicSourceMangaDex  = "mangadex"
)

// defaultAddSearchTimeout bounds one Add New metadata search (spec: 10 s),
// and the author lookup an audiobook's add makes.
const defaultAddSearchTimeout = 10 * time.Second

// MetadataLookup is Options.MetadataLookup's type: one lookup of an item by
// its ids through catalog's metadata gateway, the same shape as
// MetadataSearch. cmd/ui binds it to rpc.catalog.metadata.lookup exactly as
// it binds the search, so the ui still holds no requester (ui/guard_test.go).
// Add New asks it for an Audible author by ASIN, the audiobook's author link
// (2026-11-10 design D11, §5.6; audiobookAuthorRef).
type MetadataLookup func(ctx context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error)

// monitorNewAllOrNone is the monitor-new choice of a kind with the flag
// alone (a comic's spec.monitorNewIssues) or the two-mode enum (an
// author's spec.monitorNewItems).
var monitorNewAllOrNone = []views.AddOption{{Value: "all", Label: "All"}, {Value: "none", Label: "None"}}

// addKinds is Add New per library tab (docs/superpowers/specs/
// 2026-09-29-add-new-design.md; the Comics and Audiobooks tabs since the
// 2026-11-10 design §9.1): the kind it adds, the provider id key its hits
// carry, the profile media kind, and the kind's own monitor choices.
var addKinds = map[cards.Tab]views.AddKind{
	cards.TabMovies: {
		Tab: cards.TabMovies, Kind: mediakind.Movie, Label: "Movie", RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_MOVIE, IDKey: metadata.KeyTMDB,
		ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_VIDEO,
		Monitor: []views.AddOption{
			{Value: "movieOnly", Label: "Movie only"},
			{Value: "movieAndCollection", Label: "Movie and collection"},
			{Value: "none", Label: "None"},
		},
		SearchOnAdd: "Start Search for Missing",
	},
	// TV and Anime both add a Series, to the folders that are theirs
	// (views.OnTab). TV offers the two types a TV series has;
	// Anime offers none, a series under an anime root being anime (anime
	// library design, 2026-11-25, §5). An anime added on TV is created
	// standard and moved to the anime root by its classification.
	cards.TabTV: seriesAddKind(cards.TabTV, "Series",
		views.AddOption{Value: "standard", Label: "Standard"}, views.AddOption{Value: "daily", Label: "Daily"}),
	cards.TabAnime: seriesAddKind(cards.TabAnime, "Anime"),
	cards.TabMusic: {
		Tab: cards.TabMusic, Kind: mediakind.Artist, Label: "Artist", RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_MUSIC, IDKey: metadata.KeyMBArtist,
		ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_MUSIC,
		Monitor: []views.AddOption{
			{Value: "all", Label: "All albums"},
			{Value: "future", Label: "Future albums"},
			{Value: "missing", Label: "Missing albums"},
			{Value: "existing", Label: "Existing albums"},
			{Value: "latest", Label: "Latest album"},
			{Value: "first", Label: "First album"},
			{Value: "none", Label: "None"},
		},
		MonitorNew:  []views.AddOption{{Value: "all", Label: "All"}, {Value: "none", Label: "None"}, {Value: "new", Label: "New"}},
		SearchOnAdd: "Start Search for Missing",
	},
	cards.TabBooks: {
		Tab: cards.TabBooks, Kind: mediakind.Author, Label: "Author", RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_BOOK, IDKey: metadata.KeyOpenLibraryAuthor,
		ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_BOOK,
		Monitor: []views.AddOption{
			{Value: "all", Label: "All books"},
			{Value: "future", Label: "Future books"},
			{Value: "missing", Label: "Missing books"},
			{Value: "existing", Label: "Existing books"},
			{Value: "none", Label: "None"},
		},
		MonitorNew:  monitorNewAllOrNone,
		SearchOnAdd: "Start Search for Missing",
	},
	// A comic's hits come from whichever comic provider answers (the
	// metadata gateway asks its ComicProviders in priority order; a
	// ComicVine hit carries a comicvine id, a MangaDex one a mangadex id),
	// so the hit's id key says the source the Comic is created with. Each
	// key is spelled as the source, which is how the clients key them
	// (metadata.KeyComicVine; extid.KeyMangaDex, which the ui binary never
	// links -- TestMangaDexHitsAreKeyedAsTheClientKeysThem holds the
	// spelling).
	cards.TabComics: {
		Tab: cards.TabComics, Kind: mediakind.Comic, Label: "Comic", RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_COMIC,
		IDKey: metadata.KeyComicVine,
		IDKeys: []views.AddIDKey{
			{Key: metadata.KeyComicVine, Source: comicSourceComicVine, Label: "ComicVine"},
			{Key: comicSourceMangaDex, Source: comicSourceMangaDex, Label: "MangaDex"},
		},
		ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_COMIC,
		Monitor: []views.AddOption{
			{Value: "all", Label: "All issues"},
			{Value: "future", Label: "Future issues"},
			{Value: "missing", Label: "Missing issues"},
			{Value: "existing", Label: "Existing issues"},
			{Value: "none", Label: "None"},
		},
		MonitorNew:  monitorNewAllOrNone,
		SearchOnAdd: "Start Search for Missing Issues",
	},
	cards.TabAudiobooks: {
		Tab: cards.TabAudiobooks, Kind: mediakind.Audiobook, Label: "Audiobook", RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_AUDIOBOOK,
		IDKey: metadata.KeyASIN, ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_AUDIOBOOK,
		SearchOnAdd: "Start Search",
	},
}

// altAddKinds are a tab's further Add New kinds, reached with ?kind=<kind>
// (views.AddKind.Alternate): the Books tab adds an Author, or a standalone
// Book -- an Open Library work with no author, its own profile and root
// folder (2026-11-10 design §9.1, §9.3). A Book has no add options, so
// its form offers the root, the profile and monitored alone.
var altAddKinds = map[cards.Tab][]views.AddKind{
	cards.TabBooks: {{
		Tab: cards.TabBooks, Kind: mediakind.Book, Label: "Book", RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_BOOK, IDKey: metadata.KeyOpenLibraryWork,
		ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_BOOK, Alternate: true,
	}},
}

// searchHit decodes one search result: a MovieHit's lower-case keys and a
// SearchHit's field names alike, since encoding/json matches keys without
// regard to case. The kind-specific fields are metadata.SearchHit's (task
// C4a): a comic volume's publisher, issue count and start year (2026-11-10
// design §9.4), an audiobook's authors -- each with the Audible author's
// ASIN the author link looks up (D11) -- narrators and release date (§9.5),
// and a manga's creators under authors; every one empty for a kind that
// has none.
type searchHit struct {
	IDs    map[string]string `json:"ids"`
	Title  string            `json:"title"`
	Year   int32             `json:"year"`
	Poster string            `json:"poster"`

	Publisher   string      `json:"publisher"`
	IssueCount  int32       `json:"issueCount"`
	StartYear   *int32      `json:"startYear"`
	Authors     []hitPerson `json:"authors"`
	Narrators   []string    `json:"narrators"`
	ReleaseDate *time.Time  `json:"releaseDate"`
}

// hitPerson is one credited person of a hit (metadata.NamedRef): an
// audiobook's author with the ASIN of their Audible page, a manga's creator
// with none.
type hitPerson struct {
	Name string `json:"name"`
	ASIN string `json:"asin"`
}

// addKind is the kind the request's tab adds: the tab's own, or the
// alternate its "kind" (a query on a GET, a hidden field on the POST)
// names.
func (s *Server) addKind(r *http.Request) (views.AddKind, bool) {
	tab := cards.Tab(r.PathValue("tab"))
	k, ok := addKinds[tab]
	if !ok {
		return views.AddKind{}, false
	}
	if want := r.FormValue("kind"); want != "" && want != string(k.Kind) {
		for _, alt := range altAddKinds[tab] {
			if string(alt.Kind) == want {
				return alt, true
			}
		}
		return views.AddKind{}, false
	}
	return k, true
}

// tabKinds is every kind a tab's Add New adds, its own first: the page's
// kind switch when there are two.
func tabKinds(tab cards.Tab) []views.AddKind {
	k, ok := addKinds[tab]
	if !ok {
		return nil
	}
	return append([]views.AddKind{k}, altAddKinds[tab]...)
}

// seriesAddKind is Add New for a Series on tab, offering types.
func seriesAddKind(tab cards.Tab, label string, types ...views.AddOption) views.AddKind {
	return views.AddKind{
		Tab: tab, Kind: mediakind.Series, Label: label, RootKind: pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES, IDKey: metadata.KeyTVDB,
		ProfileKind: pb.ProfileMediaKind_PROFILE_MEDIA_KIND_VIDEO,
		// Every season but the specials first, so it is the default: a
		// monitored series monitors all of its seasons (owner, 2026-10-27).
		Monitor: []views.AddOption{
			{Value: "unmonitorSpecials", Label: "All seasons, no specials"},
			{Value: "all", Label: "All episodes"},
			{Value: "future", Label: "Future episodes"},
			{Value: "missing", Label: "Missing episodes"},
			{Value: "existing", Label: "Existing episodes"},
			{Value: "firstSeason", Label: "First season"},
			{Value: "lastSeason", Label: "Last season"},
			{Value: "pilot", Label: "Pilot"},
			{Value: "recent", Label: "Recent episodes"},
			{Value: "none", Label: "None"},
		},
		MonitorNew:  monitorNewAllOrNone,
		SeriesTypes: types,
		SearchOnAdd: "Start Search for Missing",
	}
}

// addChoices lists the root folders of k's own kind -- a book root for an
// Author, never an audiobook or comic one, which the rescan would read as
// its own kind -- each valued "namespace/name" so the item is created
// beside its root folder, and the quality profiles of k's media kind; and
// each root's default profile, by its value.
func (s *Server) addChoices(ctx context.Context, k views.AddKind) (roots, profiles []views.AddOption, rootDefs map[string]views.AddFormDefaults) {
	rootDefs = map[string]views.AddFormDefaults{}
	for _, rf := range s.rootFoldersOf(ctx, k.RootKind) {
		// On its tab: a series folder is TV's or Anime's.
		if views.OnTab(rf, k.Tab) {
			v := s.opts.Namespace + "/" + rf.GetId()
			roots = append(roots, views.AddOption{Value: v, Label: rf.GetId() + " (" + rf.GetPath() + ")"})
			rootDefs[v] = formDefaults(k, rf.GetDefaults())
		}
	}
	return roots, s.profileOptionsOf(ctx, k.ProfileKind), rootDefs
}

// formDefaults are a root's defaults as a form starts from them, the
// values rootDefaults gives a post that leaves them all out.
func formDefaults(k views.AddKind, d *pb.RootFolderDefaults) views.AddFormDefaults {
	var req actions.AddRequest
	rootDefaults(&req, k, url.Values{}, d)
	return views.AddFormDefaults{
		Profile: req.QualityProfileRef, Monitored: req.Monitored, Monitor: req.Monitor, MonitorNew: req.MonitorNewItems, Region: req.Region,
	}
}

// addRegion is the Audible marketplace an audiobook search asks in and an
// added audiobook takes (2026-11-10 design §4.8, §9.5): the first
// audiobook root's defaults.region, by name, else us. Every other kind has
// none.
func (s *Server) addRegion(ctx context.Context, k views.AddKind) string {
	if k.Kind != mediakind.Audiobook {
		return ""
	}
	for _, rf := range s.rootFoldersOf(ctx, k.RootKind) {
		if r := rf.GetDefaults().GetRegion(); r != "" {
			return r
		}
	}
	return regionUS
}

// inLibrary maps each of the provider ids asked for that an item of k's
// kind holds to the item's detail path, as the data service answers them
// (InLibrary): a comic's "<source>:<id>", an audiobook's "asin:<id>", a
// book's "olid:<id>" (providerKey), a movie's bare TMDB id.
func (s *Server) inLibrary(ctx context.Context, k views.AddKind, ids []string) map[string]string {
	out := map[string]string{}
	ns := s.opts.Namespace
	if s.opts.Data == nil || s.opts.Data.Library == nil || len(ids) == 0 {
		return out
	}
	resp, err := s.opts.Data.Library.InLibrary(ctx, &pb.InLibraryRequest{Kind: cards.KindEnum(k.Kind), ProviderIds: ids})
	if err != nil {
		logging.FromContext(ctx).Error("ask the library for the ids held", "err", err)
		return out
	}
	for id, name := range resp.GetItems() {
		out[id] = "/library/" + ns + "/" + string(k.Kind) + "/" + name
	}
	return out
}

// providerKey is the library card's ProviderID for a hit of k's kind, the
// key inLibrary's map carries (the ids InLibrary is asked in).
func providerKey(k views.AddKind, source, id string) string {
	switch k.Kind {
	case mediakind.Comic:
		return source + ":" + id
	case mediakind.Audiobook:
		return cards.ProviderIDASIN + ":" + id
	case mediakind.Book:
		return cards.ProviderIDOpenLibrary + ":" + id
	}
	return id
}

func (s *Server) handleAddPage(w http.ResponseWriter, r *http.Request) {
	k, ok := s.addKind(r)
	if !ok {
		notFound(w, r)
		return
	}
	// ?q fills the box and searches at once: the library typeahead's
	// "Add a new …" carries what the reader typed (2026-10-01). ?folder and
	// ?root arrive with it from the Unmatched page's "Search Add New" on a
	// folder the scan could not identify (the 2026-11-10 non-video
	// libraries design's D20): every hit's form pins that folder.
	query := r.URL.Query()
	// The kind switch's toggle asked (htmx's HX-Trigger is its id): the
	// focus stays on the switch (R5-add-flow-2). The two answers differ.
	switched := r.Header.Get("HX-Trigger") == views.AddKindToggleID(k.Kind)
	w.Header().Add("Vary", "HX-Trigger")
	s.renderAddPage(w, r, k, http.StatusOK, views.AddPageData{
		Query: strings.TrimSpace(query.Get("q")), Folder: strings.TrimSpace(query.Get("folder")), Root: query.Get("root"),
		Switched: switched,
	})
}

// renderAddPage renders the Add New page from d, which carries the error
// and the owner's search and form after a rejected add.
func (s *Server) renderAddPage(w http.ResponseWriter, r *http.Request, k views.AddKind, status int, d views.AddPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	d.Kind, d.Kinds, d.Available = k, tabKinds(k.Tab), s.opts.MetadataSearch != nil
	if err := views.AddPage(d).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render add page", "err", err)
	}
}

func (s *Server) handleAddSearch(w http.ResponseWriter, r *http.Request) {
	k, ok := s.addKind(r)
	if !ok {
		notFound(w, r)
		return
	}
	query := r.URL.Query()
	q := strings.TrimSpace(query.Get("q"))
	res := views.AddResultsData{
		Kind: k, Query: q, Region: s.addRegion(r.Context(), k),
		Folder: strings.TrimSpace(query.Get("folder")), Root: query.Get("root"),
	}
	// The query rides the page's own URL (HX-Replace-Url), so the field
	// and the results agree after Back, Forward or a reload: the Add page
	// with ?q= searches as it loads (R1-add-flow-6).
	if isHTMX(r) {
		page := views.AddPageURL(k, q)
		if fq := views.AddFolderQuery(res.Folder, res.Root); fq != "" {
			if strings.Contains(page, "?") {
				page += "&" + fq
			} else {
				page += "?" + fq
			}
		}
		w.Header().Set("Hx-Replace-Url", page)
	}
	// An emptied field is the page's own start again, and one character
	// its hint; neither asks a provider (R1-add-flow-7).
	switch {
	case q == "":
		res.Start = true
	case utf8.RuneCountInString(q) < 2:
		res.Prompt = true
	case s.opts.MetadataSearch == nil:
		res.Error = "Metadata search is not available: the ui has no connection to the catalog metadata service."
	default:
		s.addSearch(r.Context(), k, q, &res)
		if res.RetryURL != "" {
			// A retry keeps the folder the hits' forms pin.
			if fq := views.AddFolderQuery(res.Folder, res.Root); fq != "" {
				res.RetryURL += "&" + fq
			}
		}
		s.folderFormDefaults(r.Context(), k, &res)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.AddAnswer(res).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render add results", "err", err)
	}
}

// sourceAnswer is one metadata search's answer: the source it asked for
// (a comic's ComicVine or MangaDex; the zero AddIDKey for a kind with one
// provider set), the gateway's response and the request's own error.
type sourceAnswer struct {
	source views.AddIDKey
	resp   schema.MetadataResponse
	err    error
}

// addSearch runs k's metadata search for q into res: one request for a kind
// whose gateway search asks its providers in priority order, and for a
// kind with several id keys (a comic, design §9.4) one request per source,
// MetadataRequest.Source naming it (task C4a), run at once under the one
// search deadline and merged in the keys' order -- ComicVine's volumes,
// then MangaDex's manga, each hit badged with its source -- so a manga
// appears beside the volumes where the gateway's unnamed search answered
// from the first provider alone.
//
// A source no provider is configured for is skipped as long as another
// answered; every source unconfigured is the "no provider" prompt. A source
// that failed or did not answer is logged and skipped while another found
// something -- a reader sees ComicVine's hits when MangaDex is down.
//
// An empty answer never hides a source that was not heard (talos,
// 2026-12-13: with no ComicVine provider, and then with ComicVine's limiter
// turning each search away, MangaDex, which holds manga, answered "nothing"
// for a western title and the page said "No matches"): when no source found
// anything, a failed source is the error shown, with the retry, and an
// unconfigured one is named under "No matches" (AddResultsData.Unsearched).
func (s *Server) addSearch(ctx context.Context, k views.AddKind, q string, res *views.AddResultsData) {
	// The searches run under the one deadline; the hits' library check and
	// the form's choices read under the request's own, so a source that
	// timed out never costs the hits another source answered their root
	// folders and profiles.
	searchCtx, cancel := context.WithTimeout(ctx, s.addSearchTimeout)
	defer cancel()
	sources := k.IDKeys
	if len(sources) == 0 {
		sources = []views.AddIDKey{{}}
	}
	answers := make([]sourceAnswer, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := s.opts.MetadataSearch(searchCtx, schema.MetadataRequest{Kind: schema.KindOf(k.Kind), Text: q, Region: res.Region, Source: src.Source})
			answers[i] = sourceAnswer{source: src, resp: resp, err: err}
		}()
	}
	wg.Wait()

	var (
		hits       []views.AddHit
		answered   bool
		firstFail  *sourceAnswer
		unsearched []string
	)
	for i := range answers {
		a := &answers[i]
		switch {
		case a.err == nil && a.resp.Error == "":
			answered = true
			hits = append(hits, s.addHits(ctx, k, a.source.Source, a.resp.Results)...)
		case a.err == nil && noProviderConfigured(a.resp.Error):
			// An unconfigured source is skipped; the "no provider" prompt
			// follows below from no source having answered or failed.
			if a.source.Label != "" {
				unsearched = append(unsearched, a.source.Label)
			}
		default:
			if firstFail == nil {
				firstFail = a
			}
			logging.FromContext(ctx).Warn("add new: metadata search failed", "kind", k.Kind, "source", a.source.Source, "err", a.err, "response", a.resp.Error)
		}
	}
	switch {
	case answered && (len(hits) > 0 || firstFail == nil):
		res.Hits, res.Unsearched = hits, unsearched
		res.RootFolders, res.Profiles, res.RootDefaults = s.addChoices(ctx, k)
	case firstFail == nil:
		res.NoProvider = true
	case firstFail.err == nil && strings.Contains(firstFail.resp.Error, metadata.ErrLimiterRefused.Error()):
		// The provider's own pace, not an outage: its turn did not come
		// inside the search's deadline.
		who := firstFail.source.Label
		if who == "" {
			who = "The metadata provider"
		}
		res.Error = who + " is at its request limit and could not answer in time. Try again in a moment."
		res.RetryURL = views.AddSearchURL(k, q)
	case firstFail.err != nil && (errors.Is(firstFail.err, context.DeadlineExceeded) || errors.Is(firstFail.err, events.ErrNoResponders) || searchCtx.Err() != nil):
		// Slow, or down: NATS answers "no responders" at once when
		// nothing serves the subject.
		res.Error = "Metadata search is not responding."
		res.RetryURL = views.AddSearchURL(k, q)
	case firstFail.err != nil:
		res.Error = clampMessage("Metadata search failed: " + firstFail.err.Error())
	default:
		res.Error = clampMessage(firstFail.resp.Error)
	}
}

// noProviderConfigured reads the gateway's "no <kind> metadata provider is
// configured to search" and its source-named form, "no <kind> metadata
// provider of type <source> is configured to search" (task C4a).
func noProviderConfigured(msg string) bool {
	return strings.Contains(msg, "metadata provider") && strings.Contains(msg, "is configured to search")
}

// addHits decodes the search results, drops a hit with no id for k, and
// marks one already in the library with its detail path. A kind with
// several id keys (a comic's ComicVine or MangaDex id) reads the key of
// the source the search asked for, so a hit MangaDex answered is a MangaDex
// comic whatever other ids it names; a search that named no source takes
// the first key a hit carries, which also names the hit's source.
func (s *Server) addHits(ctx context.Context, k views.AddKind, source string, results [][]byte) []views.AddHit {
	type found struct {
		h                 searchHit
		id, src, srcLabel string
	}
	decoded := make([]found, 0, len(results))
	keys := make([]string, 0, len(results))
	for _, raw := range results {
		var h searchHit
		if json.Unmarshal(raw, &h) != nil {
			continue
		}
		id, src, sourceLabel := hitID(k, source, h.IDs)
		if id == "" {
			continue
		}
		decoded = append(decoded, found{h: h, id: id, src: src, srcLabel: sourceLabel})
		keys = append(keys, providerKey(k, src, id))
	}
	library := s.inLibrary(ctx, k, keys)
	hits := make([]views.AddHit, 0, len(decoded))
	for _, f := range decoded {
		h, id, src, sourceLabel := f.h, f.id, f.src, f.srcLabel
		hit := views.AddHit{
			ID: id, Source: src, SourceLabel: sourceLabel, Title: h.Title, Year: h.Year,
			Poster: s.searchArt.URL(h.Poster), InLibrary: library[providerKey(k, src, id)],
			Publisher: h.Publisher, IssueCount: h.IssueCount, Narrators: h.Narrators,
		}
		if hit.Year == 0 && h.StartYear != nil {
			hit.Year = *h.StartYear
		}
		if h.ReleaseDate != nil {
			hit.Release = h.ReleaseDate.UTC().Format("2 Jan 2006")
		}
		for _, p := range h.Authors {
			if p.Name != "" {
				hit.Authors = append(hit.Authors, views.AddPerson{Name: p.Name, ASIN: p.ASIN})
			}
		}
		hits = append(hits, hit)
	}
	return hits
}

// hitID is the id a hit carries for k, and for a kind with several id keys
// the source and its label the key names: the key of source when the
// search named one, else the first key the hit carries; "" when the hit
// has none.
func hitID(k views.AddKind, source string, ids map[string]string) (id, src, label string) {
	if len(k.IDKeys) == 0 {
		return ids[k.IDKey], "", ""
	}
	for _, key := range k.IDKeys {
		if source != "" && key.Source != source {
			continue
		}
		if id := ids[key.Key]; id != "" {
			return id, key.Source, key.Label
		}
	}
	return "", "", ""
}

// clampMessage keeps a provider's error to a line a page can show.
func clampMessage(s string) string {
	const limit = 300
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit]) + "…"
}

func (s *Server) handleAddCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		if isHTMX(r) {
			addFormError(w, r, "invalid", "The form could not be read.")
			return
		}
		if k, ok := addKinds[cards.Tab(r.PathValue("tab"))]; ok {
			s.renderAddPage(w, r, k, http.StatusBadRequest, views.AddPageData{ErrorCode: "invalid", Error: "The form could not be read."})
			return
		}
		notFound(w, r)
		return
	}
	k, ok := s.addKind(r)
	if !ok {
		notFound(w, r)
		return
	}
	id, source := r.PostFormValue("id"), r.PostFormValue("source")
	// The library may hold this item under another name -- a retitled
	// film, one a rescan named from its folder -- so it is looked up by
	// provider id first; the name only guards a concurrent add.
	key := providerKey(k, source, id)
	if path, ok := s.inLibrary(r.Context(), k, []string{key})[key]; ok && id != "" {
		seeOther(w, r, path)
		return
	}
	// The posted root folder names the item's namespace, so it must be one
	// this page offers: a hand-made POST cannot pick any namespace, or a
	// root folder of another kind.
	posted := r.PostFormValue("rootFolder")
	roots, _, _ := s.addChoices(r.Context(), k)
	if !slices.ContainsFunc(roots, func(o views.AddOption) bool { return o.Value == posted }) {
		s.rejectAdd(w, r, k, fmt.Errorf("%w: %q is not a %s root folder", actions.ErrInvalid, posted, k.Label))
		return
	}
	ns, root, _ := strings.Cut(posted, "/")
	req := actions.AddRequest{
		Kind: k.Kind, Namespace: ns, Title: r.PostFormValue("title"), ProviderID: id, Source: source,
		RootFolderRef: root, QualityProfileRef: r.PostFormValue("qualityProfile"),
		Monitored: checked(r, "monitored"), Monitor: r.PostFormValue("monitor"),
		SearchOnAdd: checked(r, "searchOnAdd"), MinimumAvailability: r.PostFormValue("minimumAvailability"),
		SeriesType: r.PostFormValue("seriesType"), SeasonFolder: checked(r, "seasonFolder"),
		SearchCutoffUnmet: checked(r, "searchCutoffUnmet"), MonitorNewItems: r.PostFormValue("monitorNewItems"),
		ComicKind: r.PostFormValue("comicKind"), Region: r.PostFormValue("region"),
		Folder: r.PostFormValue("folder"),
	}
	rf := s.rootFolderNamed(r.Context(), root)
	if rf != nil {
		rootDefaults(&req, k, r.PostForm, rf.GetDefaults())
	}
	if k.Kind == mediakind.Series {
		// The root folder decides: a series under an anime root is anime,
		// and under any other it is one of the types the page offers.
		// A hand-made POST cannot say otherwise.
		switch {
		case rf != nil && cards.AnimeRootOf(rf):
			req.SeriesType = seriesTypeAnime
		case !slices.ContainsFunc(k.SeriesTypes, func(o views.AddOption) bool { return o.Value == req.SeriesType }):
			s.rejectAdd(w, r, k, fmt.Errorf("%w: a series under %s is %s; an anime is added on the Anime tab, or here as a standard series, which its metadata then moves",
				actions.ErrInvalid, root, seriesTypeChoice(k.SeriesTypes)))
			return
		}
	}
	// The request is checked before the author link is resolved, so a form
	// AddItem refuses (no profile, an id that cannot key the kind) never
	// spends the lookup's gateway round trip.
	if err := actions.Validate(req); err != nil {
		s.rejectAdd(w, r, k, err)
		return
	}
	if err := s.checkFolderFree(r.Context(), k, req, rf); err != nil {
		s.rejectAdd(w, r, k, err)
		return
	}
	if k.Kind == mediakind.Audiobook {
		req.AuthorRef = s.audiobookAuthorRef(r.Context(), ns, root, r.PostFormValue("authorName"), r.PostFormValue("authorASIN"), req.Region)
	}
	name, _, err := s.opts.Actions.AddItem(r.Context(), req)
	if err != nil {
		s.rejectAdd(w, r, k, err)
		return
	}
	// A plain form follows the 303; the sheet's htmx post an HX-Redirect to
	// the same page (seeOther).
	seeOther(w, r, "/library/"+ns+"/"+string(k.Kind)+"/"+name)
}

// seriesTypeChoice reads a tab's series types as a choice: "standard or
// daily".
func seriesTypeChoice(types []views.AddOption) string {
	names := make([]string, 0, len(types))
	for _, o := range types {
		names = append(names, o.Value)
	}
	return strings.Join(names, " or ")
}

// checkFolderFree refuses an add that pins req.Folder when an item of the
// root already holds that folder (cards.FolderHolderOf: pins it, or
// resolved its status.path to it), read through the ui's reader: one
// folder holds one item (the 2026-11-10 non-video libraries design's D20).
// The Unmatched page's folder row stands until the root's next scan, so a
// second "Add as" -- the other candidate, after the first proved wrong --
// would otherwise pin a second item to the folder, every later scan of it
// would read the two as ambiguous and attribute nothing, and a delete of
// either with its files would remove the folder they share, since no
// MediaFile of it guards it. An item of the add's own provider id is not
// another: the add is that item, which AddItem answers as existing. A
// kind that pins no folder, or an add with none, is not checked; a pin
// that cannot be checked -- no reader bound, or the list failed -- is
// refused, never risked.
func (s *Server) checkFolderFree(ctx context.Context, k views.AddKind, req actions.AddRequest, rf *pb.RootFolder) error {
	folder := strings.TrimRight(strings.TrimSpace(req.Folder), "/")
	if folder == "" {
		return nil
	}
	switch k.Kind {
	case mediakind.Artist, mediakind.Author, mediakind.Audiobook:
	default:
		return nil // buildItem pins no folder on any other kind
	}
	if s.opts.Data == nil {
		return fmt.Errorf("add new: the folder %q cannot be checked for an item already in it: the ui has no data service", folder)
	}
	others, err := s.folderItems(ctx, k.Kind, req.ProviderID)
	if err != nil {
		return fmt.Errorf("add new: the folder %q could not be checked for an item already in it: %w", folder, err)
	}
	holder, ok := cards.FolderHolderOf(others, req.RootFolderRef, rf.GetPath(), folder)
	if !ok {
		return nil
	}
	kind := strings.ToLower(k.Label)
	return fmt.Errorf("%w: the folder %q already holds the %s %s/%s, and a folder holds one item: delete that %s, or move it out of the folder, before adding another to it",
		actions.ErrInvalid, folder, kind, req.Namespace, holder.Name, kind)
}

// folderItems are the items of kind -- an Artist, an Author or an
// Audiobook -- as folders hold them, but the one of the provider id
// providerID, which an add of it is.
func (s *Server) folderItems(ctx context.Context, kind mediakind.Kind, providerID string) ([]cards.FolderItem, error) {
	var out []cards.FolderItem
	add := func(id, provider, root, pin, at string) {
		if provider != providerID {
			out = append(out, cards.FolderItem{Name: id, Root: root, Pin: pin, Path: at})
		}
	}
	switch kind {
	case mediakind.Artist:
		req := &pb.ListArtistsRequest{PageSize: listPage}
		for {
			page, err := s.opts.Data.Artists.ListArtists(ctx, req)
			if err != nil {
				return nil, err
			}
			for _, a := range page.GetArtists() {
				add(a.GetId(), a.GetMusicBrainzId(), a.GetRootFolder(), a.GetFolder(), a.GetState().GetPath())
			}
			if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	case mediakind.Author:
		req := &pb.ListAuthorsRequest{PageSize: listPage}
		for {
			page, err := s.opts.Data.Authors.ListAuthors(ctx, req)
			if err != nil {
				return nil, err
			}
			for _, a := range page.GetAuthors() {
				add(a.GetId(), a.GetOpenLibraryId(), a.GetRootFolder(), a.GetFolder(), a.GetState().GetPath())
			}
			if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	case mediakind.Audiobook:
		req := &pb.ListAudiobooksRequest{PageSize: listPage}
		for {
			page, err := s.opts.Data.Audiobooks.ListAudiobooks(ctx, req)
			if err != nil {
				return nil, err
			}
			for _, a := range page.GetAudiobooks() {
				add(a.GetId(), a.GetAsin(), a.GetRootFolder(), a.GetFolder(), a.GetState().GetPath())
			}
			if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
				return out, nil
			}
		}
	}
	return nil, nil
}

// rootFolderNamed is the RootFolder name of the data service, or nil. Its
// callers take the name from a choice the page offered, every one of the
// namespace this ui serves.
func (s *Server) rootFolderNamed(ctx context.Context, name string) *pb.RootFolder {
	if s.opts.Data == nil || name == "" {
		return nil
	}
	rf, err := s.opts.Data.RootFolders.GetRootFolder(ctx, &pb.GetRootFolderRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read a root folder", "root", name, "err", err)
		}
		return nil
	}
	return rf
}

// seriesTypeAnime is the series type an anime root makes a series.
const seriesTypeAnime = "anime"

// rootDefaults fills each field of req the post left out -- absent, not
// posted empty -- from the root folder's defaults, which RootFolderSpec
// says are applied to the items added under it: the quality profile
// (defaults.qualityProfileRef), monitored (defaults.monitored, unset
// true), the monitor mode (none under a root not monitored by default,
// when k offers it: its children are opt-in, owner 2026-11-28, as a root
// scan creates them), the monitor-new mode (defaults.monitorNewItems, when
// it is one k offers), an audiobook's region (defaults.region) and, on the three kinds
// a root scan creates from their folders (an Artist, an Author, an
// Audiobook), the root's tags (defaults.tags, which the scan and an import
// list give the items they create). The Add New form posts every one of
// them but the tags, so only a post that leaves them out reads the root:
// the Unmatched page's "Add as" on a folder the scan could not identify
// (the 2026-11-10 non-video libraries design's D20), which posts the hit,
// the root and the folder alone and so adds the item as the root scan
// would have created it -- the root's profile, monitoring and tags, the
// kind's own monitor mode, and no search (searchOnAdd left out is false;
// D16: a scan never starts a search storm). An Unmatched folder's Add New
// form starts from the same values (folderFormDefaults).
func rootDefaults(req *actions.AddRequest, k views.AddKind, form url.Values, d *pb.RootFolderDefaults) {
	if d == nil {
		d = &pb.RootFolderDefaults{}
	}
	absent := func(name string) bool { _, ok := form[name]; return !ok }
	if absent("qualityProfile") {
		req.QualityProfileRef = d.GetQualityProfile()
	}
	if absent("monitored") {
		req.Monitored = d.Monitored == nil || d.GetMonitored()
	}
	if absent("monitor") && d.Monitored != nil && !d.GetMonitored() && slices.ContainsFunc(k.Monitor, func(o views.AddOption) bool { return o.Value == "none" }) {
		req.Monitor = "none"
	}
	if mode := lower(d.GetMonitorNewItems()); absent("monitorNewItems") && slices.ContainsFunc(k.MonitorNew, func(o views.AddOption) bool { return o.Value == mode }) {
		req.MonitorNewItems = mode
	}
	if absent("region") && k.Kind == mediakind.Audiobook {
		req.Region = d.GetRegion()
	}
	if absent("tags") && foldersAddedAs(k.Kind) {
		req.Tags = slices.Clone(d.GetTags())
	}
}

// foldersAddedAs reports whether kind is one a root scan creates from its
// folder -- an Artist, an Author or an Audiobook (views.FolderKind) --
// which takes the root's tags when added.
func foldersAddedAs(kind mediakind.Kind) bool {
	switch kind {
	case mediakind.Artist, mediakind.Author, mediakind.Audiobook:
		return true
	}
	return false
}

// folderFormDefaults sets res.FolderDefaults for an Unmatched folder's Add
// New (res.Folder set, res.Root one of res.RootFolders, the 2026-11-10
// non-video libraries design's D20): the values every hit's form starts
// from are the root's defaults as rootDefaults gives them to the Unmatched
// page's "Add as" -- its profile, monitored, monitor-new mode and region,
// and no search -- so the folder's two routes add the same item, and a
// root set unmonitored before an existing library's first scan (D16) is
// not monitored, nor its missing albums searched, by a box ticked from
// the start. Without a folder, or with a root the form does not offer, it
// is left nil and the forms start as Add New's always have.
func (s *Server) folderFormDefaults(ctx context.Context, k views.AddKind, res *views.AddResultsData) {
	res.FolderDefaults = nil
	if res.Folder == "" || res.Root == "" || !slices.ContainsFunc(res.RootFolders, func(o views.AddOption) bool { return o.Value == res.Root }) {
		return
	}
	_, name, _ := strings.Cut(res.Root, "/")
	rf := s.rootFolderNamed(ctx, name)
	if rf == nil {
		return
	}
	fd := formDefaults(k, rf.GetDefaults())
	res.FolderDefaults = &fd
}

// audiobookAuthorRef is the Author an added audiobook is linked to
// (spec.authorRef; 2026-11-10 design D11, §5.6), among the Authors of the
// root folder it is added under: an audiobook's author is the artist of
// its own library, whose folder holds the audiobook and takes the
// artist.nfo and the photo, so an Author of books under a book root is no
// candidate (2026-12-13), and the same person is an Author of each library
// they are in.
//
// The Author known by the hit's first author's Audible id (the form's
// authorASIN, an Author's spec.asin) is it, without a name read: the one
// the Audiobook controller filed an earlier audiobook of theirs under.
// Otherwise it is the Author whose name is the hit's first author's -- the
// form carries it as authorName -- names compared through release.TitleNorm
// so case, punctuation and accents do not part "Ursula K. Le Guin" from
// "ursula k le guin". When the author has an Audible page it is also looked
// up through the metadata gateway (Options.MetadataLookup, Kind author with
// ids {asin, region}: Audnexus's /authors/{asin}, task C4a), and the name
// it answers is a second rendering of the same person to match by, since
// the providers spell one author differently ("frank herbert"). The form
// resolves no Book (Add New sets no bookRef), from whose author the ref
// would otherwise come.
//
// Exactly one Author links: the one both names match, or the one only one
// of them does. None, two (two Authors of one name, or the two names
// naming different Authors: never a guess) and a ui with no reader bound
// all link none, logged, and never fail the add: the Audiobook is still
// created, the Audiobook controller files it under the author its metadata
// credits once that lands (audiobook.CreditedAuthor), and its Edit dialog
// links an author by hand. A lookup that failed or did not answer, an
// author Audnexus has no page for (ErrNotFound on the wire: Tolkien's
// B000AQ1S22 answers 404), an answer with no name and a ui with no lookup
// bound leave the hit's own name to decide, as the design links by name
// alone.
func (s *Server) audiobookAuthorRef(ctx context.Context, ns, root, name, asin, region string) string {
	if (name == "" && asin == "") || s.opts.Data == nil {
		return ""
	}
	log := logging.FromContext(ctx).With("author", name, "asin", asin, "namespace", ns, "rootFolder", root)
	ctx, cancel := context.WithTimeout(ctx, s.addSearchTimeout)
	defer cancel()
	var authors []*pb.Author
	req := &pb.ListAuthorsRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.Authors.ListAuthors(ctx, req)
		if err != nil {
			log.Warn("add new: list authors; no author linked", "err", err)
			return ""
		}
		for _, a := range page.GetAuthors() {
			if a.GetRootFolder() == root {
				authors = append(authors, a)
			}
		}
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			break
		}
	}
	if asin != "" {
		var known []string
		for _, a := range authors {
			if a.GetAsin() == asin {
				known = append(known, a.GetId())
			}
		}
		if len(known) == 1 {
			return known[0]
		}
	}
	names := make([]string, 0, 2)
	if name != "" {
		names = append(names, name)
	}
	if looked := s.lookupAuthorName(ctx, log, asin, region); looked != "" {
		names = append(names, looked)
	}
	matches := authorsNamed(names, authors)
	switch len(matches) {
	case 1:
		return matches[0]
	case 0:
		log.InfoContext(ctx, "add new: no Author of the audiobook author's name under its root folder; no author linked", "names", names)
	default:
		log.Info("add new: several Authors of the audiobook author's name; no author linked", "names", names, "authors", matches)
	}
	return ""
}

// lookupAuthorName is the name the metadata gateway's author lookup
// answers for an Audible author's ASIN in region, or "" when there is no
// ASIN or no lookup bound, or the lookup failed, answered an error or
// answered no name, each logged: the hit's own name is matched alone then.
func (s *Server) lookupAuthorName(ctx context.Context, log *slog.Logger, asin, region string) string {
	if asin == "" || s.opts.MetadataLookup == nil {
		return ""
	}
	ids := map[string]string{metadata.KeyASIN: asin}
	if region != "" {
		ids["region"] = region
	}
	resp, err := s.opts.MetadataLookup(ctx, schema.MetadataRequest{Kind: schema.KindOf(mediakind.Author), IDs: ids})
	switch {
	case err != nil:
		log.Warn("add new: audiobook author lookup failed; the hit's name alone is matched", "err", err)
		return ""
	case resp.Error == metadata.ErrNotFound.Error():
		log.Info("add new: the audiobook's author has no provider page; the hit's name alone is matched")
		return ""
	case resp.Error != "":
		log.Warn("add new: audiobook author lookup failed; the hit's name alone is matched", "err", resp.Error)
		return ""
	}
	var author struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(resp.Result, &author); err != nil || author.Name == "" {
		log.Warn("add new: audiobook author lookup answered no name; the hit's name alone is matched", "err", err)
		return ""
	}
	return author.Name
}

// authorsNamed is the names of the Authors whose metadata name is one of
// names through release.TitleNorm, each Author once, in the list's order;
// an Author without metadata yet has no name to match.
func authorsNamed(names []string, authors []*pb.Author) []string {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		if norm := release.TitleNorm(n); norm != "" {
			want[norm] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	var out []string
	for _, a := range authors {
		n := a.GetMetadata().GetName()
		if n == "" {
			continue
		}
		if want[release.TitleNorm(n)] {
			out = append(out, a.GetId())
		}
	}
	return out
}

// checked reads a checkbox the add form posts as a hidden "false" followed
// by the box's "true" when it is ticked: any "true" means ticked.
func checked(r *http.Request, name string) bool {
	for _, v := range r.PostForm[name] {
		if v == "true" {
			return true
		}
	}
	return false
}

// justAdded reports whether the cluster holds the Add New kind item
// namespace/name that the library view does not show yet: the view is
// rebuilt every few seconds, and an add redirects to its item at once.
func (s *Server) justAdded(ctx context.Context, namespace, kind, name string) bool {
	if s.opts.Data == nil || namespace != s.opts.Namespace {
		return false
	}
	var err error
	d := s.opts.Data
	switch mediakind.Kind(kind) {
	case mediakind.Movie:
		_, err = d.Movies.GetMovie(ctx, &pb.GetMovieRequest{Id: name})
	case mediakind.Series:
		_, err = d.Series.GetSeries(ctx, &pb.GetSeriesRequest{Id: name})
	case mediakind.Artist:
		_, err = d.Artists.GetArtist(ctx, &pb.GetArtistRequest{Id: name})
	case mediakind.Author:
		_, err = d.Authors.GetAuthor(ctx, &pb.GetAuthorRequest{Id: name})
	case mediakind.Comic:
		_, err = d.Comics.GetComic(ctx, &pb.GetComicRequest{Id: name})
	case mediakind.Audiobook:
		_, err = d.Audiobooks.GetAudiobook(ctx, &pb.GetAudiobookRequest{Id: name})
	case mediakind.Book:
		_, err = d.Books.GetBook(ctx, &pb.GetBookRequest{Id: name})
	default:
		return false
	}
	return err == nil
}

// notFoundUnlessJustAdded answers a page whose item the library view does
// not list: Add New's pending page, which reloads, when the object is
// already in the cluster (the view rebuilds within a round), else 404. Every
// kind Add New creates goes through it, so an item just created never 404s
// on the redirect that follows (W4c's leftover, 2026-11-10); a Book's page
// asks only for a standalone one (renderBookXPage), since an author's book
// is the fan-out's, never Add New's.
func (s *Server) notFoundUnlessJustAdded(w http.ResponseWriter, r *http.Request, namespace, kind, name string) {
	if s.justAdded(r.Context(), namespace, kind, name) {
		s.renderAddPending(w, r, name)
		return
	}
	notFound(w, r)
}

// renderAddPending is Add New's "being added" page, which reloads itself.
func (s *Server) renderAddPending(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.AddPending(name).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render add pending page", "err", err)
	}
}

// rejectAdd re-renders the Add New page with err and the owner's search and
// form as they submitted them, the rejected hit's form open (spec: Errors).
func (s *Server) rejectAdd(w http.ResponseWriter, r *http.Request, k views.AddKind, err error) {
	code, status := actionErrorCode(err)
	logging.FromContext(r.Context()).Error("add rejected", "kind", k.Kind, "err", err, "code", code)
	if isHTMX(r) {
		// The hit's sheet posted: its error slot takes the reason, the sheet
		// and every choice in it as the person left them (the designer's
		// ruling R2-overlay-B3). 200, or htmx swaps nothing.
		addFormError(w, r, code, err.Error())
		return
	}
	id, q := r.PostFormValue("id"), r.PostFormValue("q")
	hit := views.AddHit{ID: id, Source: r.PostFormValue("source"), Title: r.PostFormValue("title")}
	if name, asin := r.PostFormValue("authorName"), r.PostFormValue("authorASIN"); name != "" || asin != "" {
		// An audiobook's author rides the form again, so a second post
		// still links the Author.
		hit.Authors = []views.AddPerson{{Name: name, ASIN: asin}}
	}
	// An Unmatched folder's pin rides the form again, and the search box,
	// so a second post, or another search, still pins it.
	folder, root := strings.TrimSpace(r.PostFormValue("folder")), r.PostFormValue("rootFolder")
	res := &views.AddResultsData{
		Kind: k, Query: q, OpenID: id, Posted: r.PostForm, OpenErrorCode: code, OpenError: err.Error(), Region: s.addRegion(r.Context(), k),
		Hits: []views.AddHit{hit}, Folder: folder, Root: root,
	}
	res.RootFolders, res.Profiles, res.RootDefaults = s.addChoices(r.Context(), k)
	s.folderFormDefaults(r.Context(), k, res)
	s.renderAddPage(w, r, k, status, views.AddPageData{ErrorCode: code, Error: err.Error(), Query: q, Results: res, Folder: folder, Root: root})
}

// addFormError answers a hit sheet's htmx post with the reason alone, which
// lands in the sheet's error slot (#add-error-<id>) and is focused there
// (ui/assets/js/modal.js).
func addFormError(w http.ResponseWriter, r *http.Request, code, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := views.FormError(code, msg).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render add error", "err", err)
	}
}
