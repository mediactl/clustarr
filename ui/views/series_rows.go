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

package views

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/mediactl/clustarr/pkg/mediakind"
)

// SeasonRow is one season component on a series page (spec
// 2026-09-23-library-page-design): the rollup's counts and the season's
// effective monitored flag, plus the URLs its lazy load and its own page
// use. ui builds it from the Series (ui/series.go); the view only renders.
type SeasonRow struct {
	Series    string // the series' name, for the toggle's target
	Namespace string
	Number    int32
	// Title is the season's own name when the provider has one ("Book 1:
	// Water"), shown beside the label.
	Title     string
	Monitored bool
	Episodes  int32
	Files     int32
	// Missing and Downloading are the season's episodes wanted and not on
	// disk (monitored, its series too, and aired), and with a grab in
	// flight or waiting: its availability bar's red and blue (style guide
	// §7.4). Counted is whether they were read from the episodes (within
	// the bound a container's page reads its children to); a season
	// without them has no bar, and its count is of all its episodes.
	Missing, Downloading int32
	Counted              bool
	// SizeBytes is the season's files' size on disk.
	SizeBytes int64
	// NextAiring is the next air date as YYYY-MM-DD, or "".
	NextAiring string
	// Search is the season's place in the Series' season search (Wave S):
	// Queued, Searching, or "Searched: N approved" with its age; zero for
	// none.
	Search SeasonSearchBadge
	// Error is set on a component rendered as the reply to a toggle that
	// failed: the stable code (data-action-error) and the detail.
	Error ActionFailure
}

// SeasonSearchBadge is a season's search badge, from the Series'
// status.seasonSearch: Phase is the season's phase ("Queued",
// "Searching", "Answered"), Label the badge's text and Title its tooltip.
type SeasonSearchBadge struct {
	Phase, Label, Title string
	// Approved is an answered search's approved releases: the badge is
	// green only when there are some (seasonSearchTone; R5-item-video-4).
	Approved int32
}

// SearchedLabel is an answered search's badge, "Searched: 112 approved",
// or "Searched: None approved" when it approved nothing (2026-12-14,
// R5-item-video-4: "0 approved" read as an outcome in success green).
func SearchedLabel(approved int32) string {
	if approved <= 0 {
		return searchedLead + "None approved"
	}
	return fmt.Sprintf("%s%d approved", searchedLead, approved)
}

// searchedLead is what a searched badge's label leads with.
const searchedLead = "Searched: "

// Short is the badge's words on a phone's season row, after the count
// (R3-item-video-5): "112 approved" for "Searched: 112 approved", the
// label itself otherwise (Queued, Searching).
func (b SeasonSearchBadge) Short() string {
	return strings.TrimPrefix(b.Label, searchedLead)
}

// Lead is what Short drops ("Searched: "), which a phone's row keeps for
// a screen reader alone; "" when it drops nothing.
func (b SeasonSearchBadge) Lead() string {
	if strings.HasPrefix(b.Label, searchedLead) {
		return searchedLead
	}
	return ""
}

// SearchURL is the season's magnifier: the Series searches the season and
// grabs what it finds.
func (r SeasonRow) SearchURL() string { return r.URL() + "/search" }

// InteractiveSearchURL is the season's person: an interactive season
// search, its results in the season's modal.
func (r SeasonRow) InteractiveSearchURL() string { return r.URL() + "/search/interactive" }

// ActionFailure is an action's failure rendered inside the component it
// was meant to change, so the page stays usable and the failure is visible
// where it happened. Code is the stable reason ("no-writer", "invalid",
// "failed"); Message the detail. A zero value is no failure.
type ActionFailure struct {
	Code    string
	Message string
}

// MonitorURL is the season's monitor action.
func (r SeasonRow) MonitorURL() string { return r.URL() + "/monitor" }

// URL is the season's own route, which serves the episodes component to
// htmx and a page to anyone else.
func (r SeasonRow) URL() string {
	return fmt.Sprintf("/library/%s/series/%s/seasons/%d", r.Namespace, r.Series, r.Number)
}

// Tracked is the season's episodes as its bar counts them (owner,
// 2026-11-28: only monitored releases are tracked): on disk, in flight,
// or monitored, aired and missing -- Sonarr's season episodeCount; all
// its episodes while the season is not Counted.
func (r SeasonRow) Tracked() int32 {
	if r.Counted {
		return r.Files + r.Downloading + r.Missing
	}
	return r.Episodes
}

// CountLabel is the season's badge, Sonarr's "files / episodes".
func (r SeasonRow) CountLabel() string { return fmt.Sprintf("%d / %d", r.Files, r.Tracked()) }

// CountTone colours the badge as Sonarr does: green when every episode
// has its file, amber for an unmonitored season, red when a monitored one
// is missing some.
func (r SeasonRow) CountTone() string {
	switch {
	case r.Episodes > 0 && r.Files >= r.Episodes:
		return "bg-emerald-500/20 text-emerald-300"
	case !r.Monitored:
		return "bg-amber-500/20 text-amber-300"
	default:
		return "bg-red-500/20 text-red-300"
	}
}

// CountState is what the season's count means: complete, missing (a
// monitored season short of files) or idle (unmonitored, or nothing of it
// tracked yet: every episode unaired or unwanted).
func (r SeasonRow) CountState() string {
	of := r.Tracked()
	switch {
	case of > 0 && r.Files >= of:
		return "ok"
	case !r.Monitored, of == 0 && r.Counted:
		return "idle"
	default:
		return "missing"
	}
}

// CountWords is the season's count in words: "12 episodes" when every
// tracked episode is here, "9 of 12 episodes" while some are not, or its
// episodes alone ("10 episodes") while none is tracked.
func (r SeasonRow) CountWords() string {
	of := r.Tracked()
	switch {
	case of == 0:
		return fmt.Sprintf("%d %s", r.Episodes, episodeNoun(r.Episodes))
	case r.Files >= of:
		// Complete: "12 episodes", not "12 of 12" (the designer,
		// 2026-12-01).
		return fmt.Sprintf("%d %s", r.Files, episodeNoun(r.Files))
	}
	return fmt.Sprintf("%d of %d %s", r.Files, of, episodeNoun(of))
}

func episodeNoun(n int32) string {
	if n == 1 {
		return "episode"
	}
	return "episodes"
}

// Label is the season's heading; season 0 is the specials.
func (r SeasonRow) Label() string {
	if r.Number == 0 {
		return "Specials"
	}
	return fmt.Sprintf("Season %d", r.Number)
}

// EpisodeRow is one episode on a season's episodes table, Sonarr's
// episode row: the monitor bookmark, number, title, air date, status and
// the two searches.
type EpisodeRow struct {
	Namespace string
	Name      string
	// Series is the series' name, for the season page a form returns to.
	Series string
	Season int32
	Number int32
	Title  string
	// FinaleType is TVDB's finale label ("season", "series",
	// "midseason"), or "".
	FinaleType string
	// AirDate is YYYY-MM-DD, or "" when unknown; AirDateLabel is how the
	// table shows it (Sonarr's relative date: Today, Yesterday, Tomorrow,
	// else "Sep 21 2022").
	AirDate      string
	AirDateLabel string
	Monitored    bool
	HasFile      bool
	// Quality is the file's quality name, "" without a file.
	Quality string
	Phase   string
	// Status is the status cell (ui.episodeStatus).
	Status RowStatus
	// Audio is the episode's status.audio as a note (ui.audioNote).
	Audio AudioNote
	// File is the season table's view of the episode's MediaFile
	// (ui.episodeFileCells); nil without a file the ui could read.
	File *EpisodeFile
	// Error is set on a row rendered as the reply to a toggle that failed.
	Error ActionFailure
}

// EpisodeFile is what the season table shows of an episode's file past
// the status cell's quality (owner, 2026-11-04): Sonarr's Languages and
// Custom Format Score columns, the probe's video and audio, and the three
// per-file remediations -- transcode, subtitles and markers -- each a
// Cell. Every field reads the MediaFile alone, as the modal's Files table
// does.
type EpisodeFile struct {
	// Languages are the file's frozen spec.languages, the catalogue's
	// names ("English", "Japanese").
	Languages []string
	// Score is the file's frozen custom-format score.
	Score int32
	// VideoCodec is the probe's video ("HEVC 10-bit HDR10"), warned when
	// no GPU here decodes it; its tooltip the profile, resolution, frame
	// rate and bitrate.
	VideoCodec Cell
	// AudioCodec is the first audio track as Radarr labels it ("EAC3 -
	// 5.1") and how many more there are; its tooltip every track.
	AudioCodec Cell
	// Transcode is status.transcode's phase, or Transcoded for a tagged
	// file the loop holds no transcode for; its tooltip the reason.
	Transcode Cell
	// Subtitles is status.subtitles' phase, naming the languages still
	// missing; its tooltip each language's state.
	Subtitles Cell
	// Markers names the file's skip segments by kind; its tooltip their
	// times and sources.
	Markers Cell
}

// LanguagesShown is how many of a file's languages the table shows as
// badges before folding the rest behind a count: a fourteen-track pack
// takes one line.
const LanguagesShown = 3

// MoreLanguages are the languages past LanguagesShown, the count badge's
// tooltip.
func (f *EpisodeFile) MoreLanguages() []string {
	if f == nil || len(f.Languages) <= LanguagesShown {
		return nil
	}
	return f.Languages[LanguagesShown:]
}

// Cell is a short label in a tone with the detail as its tooltip. An
// empty Label renders nothing.
type Cell struct {
	Label string
	Title string
	// Tone is "done", "busy", "warn", "fail", or "" for muted.
	Tone string
}

// RowStatus is Sonarr's status cell (EpisodeStatus.tsx) on an episode's
// row and Readarr's on a book's: the first that applies of downloading, a
// pending grab, the file's quality, no air date yet (TBA), not aired or
// released, unmonitored, else missing.
type RowStatus struct {
	// Kind is the case: "downloading", "pending", "file", "tba",
	// "unaired", "unreleased", "unmonitored" or "missing".
	Kind string
	// Label is the cell's text; Title its tooltip.
	Label string
	Title string
	// Warn tones a file whose quality is below the profile's cutoff.
	Warn bool
}

// Code is the episode's Sonarr number, "1x03".
func (r EpisodeRow) Code() string { return fmt.Sprintf("%dx%02d", r.Season, r.Number) }

// SeasonEpisode is the episode's scene number, "S01E03".
func (r EpisodeRow) SeasonEpisode() string { return fmt.Sprintf("S%02dE%02d", r.Season, r.Number) }

// FinaleLabel is the finale badge's text, "" for no finale.
func (r EpisodeRow) FinaleLabel() string {
	switch r.FinaleType {
	case "season":
		return "Season Finale"
	case "series":
		return "Series Finale"
	case "midseason":
		return "Midseason Finale"
	}
	return ""
}

// URL is the episode's page, and the base of its actions' routes.
func (r EpisodeRow) URL() string { return fmt.Sprintf("/library/%s/episode/%s", r.Namespace, r.Name) }

// Ref names the episode's row for the page's selection (namespace/kind/name,
// the form the bulk routes take).
func (r EpisodeRow) Ref() string { return r.Namespace + "/episode/" + r.Name }

// MonitorURL is the episode's monitor action, the existing per-item route.
func (r EpisodeRow) MonitorURL() string { return r.URL() + "/monitor" }

// SearchURL is the episode's automatic search, the per-item "search now".
func (r EpisodeRow) SearchURL() string { return r.URL() + "/search" }

// InteractiveSearchURL starts an interactive search for the episode.
func (r EpisodeRow) InteractiveSearchURL() string { return r.URL() + "/search/interactive" }

// ReturnURL is the season page, where a form post from the row returns.
func (r EpisodeRow) ReturnURL() string {
	return fmt.Sprintf("/library/%s/series/%s/seasons/%d", r.Namespace, r.Series, r.Season)
}

// DetailsURL is the episode's details modal, to htmx; anyone else gets the
// episode's page.
func (r EpisodeRow) DetailsURL() string { return r.URL() + "/details" }

// EpisodeDetail is Sonarr's episode details modal: the episode's summary
// and file on one tab, its searches on the other.
type EpisodeDetail struct {
	Row         EpisodeRow
	SeriesTitle string
	// SeriesURL is the series' page.
	SeriesURL string
	Overview  string
	Runtime   string
	// File is the episode's file, nil without one.
	File *FileRow
	// Tab is the open tab, "details" or "search".
	Tab string
	// Search is the interactive search shown on the search tab, nil until
	// one is run.
	Search *SearchPanel
}

// SearchPanel is an interactive search's results (Sonarr's
// InteractiveSearch): the ranked releases with the decision engine's
// verdicts and each one's download button. The panel polls itself while
// Poll is set. One panel serves every kind (2026-11-10 design §9.2-§9.5):
// Kind chooses the release table's columns (Columns), and the panel polls
// and grabs through the shared /searches routes whatever the kind, so a
// poll keeps them.
type SearchPanel struct {
	// Namespace and Name are the Search's.
	Namespace string
	Name      string
	// Kind is the kind of the item searched for (spec.mediaRef.kind), which
	// picks the columns; empty on a panel for a search that did not start.
	Kind  mediakind.Kind
	Phase string
	// Gone is set when the Search no longer exists (its TTL expired).
	Gone bool
	// Failed is the reason a failed Search gives.
	Failed string
	// Indexers counts the indexers asked; IndexerErrors those that failed
	// or timed out.
	Indexers      int
	IndexerErrors int
	Results       []ReleaseRow
	// Poll is whether the panel asks again: the results, or a requested
	// grab's outcome, are not in yet.
	Poll bool
	// Error is a failed grab's, rendered above the table.
	Error ActionFailure
	// OtherTitles is how many results, at the end, are for other titles
	// (status.otherTitles): collapsed behind "N releases for other titles"
	// (Wave S).
	OtherTitles int
	// Season is set for an interactive season search, whose view filters
	// by Filter ("packs", the default, or "all"); Packs counts the results
	// that are season packs.
	Season bool
	Filter string
	Packs  int
	// RuntimeMinutes is an audiobook's runtime, which its columns estimate
	// each release's bitrate from with the release's size
	// (audiobookBitrate); 0, and unused, for every other kind.
	RuntimeMinutes int32
	// Creators are the names of the searched item's authors, a book's or
	// an audiobook's, which a row reads a release's name by: a scene name
	// writes its author and its title with nothing between them
	// (readBook). Empty when the item is not known, and for other kinds.
	Creators []string
	// Others is whether the band of releases for other titles is open
	// (?others=open). It is the panel's own state and not the browser's:
	// a poll, a filter and a grab each swap the whole panel, so every one
	// of their URLs carries it (query) and a grab made inside the band
	// answers with the band still open.
	Others bool
}

// Columns names the release table the panel draws for its Kind
// (releaseTableFor): "video" is Sonarr's and Radarr's table (a movie, an
// episode, a season or series search, and any kind the panel does not
// know, a search that did not start included); "music" an album's (design
// §9.2: Quality, Size, Age, Indexer, Peers, Score); "audiobook" an
// audiobook's (§9.5: Format, Bitrate, Size, Age, Indexer, Peers, Score);
// and "format" a book's or an issue's (§9.3, §9.4: Format, Size, Age,
// Indexer, Peers, Score), whose release's quality is its file format.
func (p SearchPanel) Columns() string {
	switch p.Kind {
	case mediakind.Album:
		return "music"
	case mediakind.Audiobook:
		return "audiobook"
	case mediakind.Book, mediakind.Issue, mediakind.Comic:
		return "format"
	}
	return "video"
}

// Pending is whether the Search has not answered yet.
func (p SearchPanel) Pending() bool {
	return !p.Gone && p.Phase != "Completed" && p.Phase != "Failed"
}

// URL is the panel's own route: the panel to htmx, a page otherwise.
func (p SearchPanel) URL() string { return fmt.Sprintf("/searches/%s/%s", p.Namespace, p.Name) }

// query is the panel's view as a query string: a season search's filter
// and the open band of other titles; "" for neither.
func (p SearchPanel) query(filter string, others bool) string {
	v := url.Values{}
	if p.Season && filter != "" {
		v.Set("filter", filter)
	}
	if others {
		v.Set("others", "open")
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// PollURL is the route the panel asks again at: its URL, with a season
// search's filter and the open band.
func (p SearchPanel) PollURL() string { return p.URL() + p.query(p.Filter, p.Others) }

// FilterURL is a season search's panel under filter ("packs" or "all"),
// the band as it is.
func (p SearchPanel) FilterURL(filter string) string {
	if p.Others {
		return p.URL() + "?filter=" + filter + "&others=open"
	}
	return p.URL() + "?filter=" + filter
}

// OthersURL is the panel with the band of other titles opened, or closed
// when it is open: what the band's row asks for.
func (p SearchPanel) OthersURL() string { return p.URL() + p.query(p.Filter, !p.Others) }

// PacksOnly is whether the panel lists season packs alone.
func (p SearchPanel) PacksOnly() bool { return p.Season && p.Filter == "packs" }

// Listed are the rows the panel lists above the fold: approved and
// rejected releases (the other titles are OtherRows), season packs alone
// under the packs filter.
func (p SearchPanel) Listed() []ReleaseRow {
	var out []ReleaseRow
	for _, r := range p.Results {
		if r.OtherTitle || (p.PacksOnly() && !r.CoversSeason) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// OtherRows are the releases for other titles, collapsed at the end; none
// under the packs filter.
func (p SearchPanel) OtherRows() []ReleaseRow {
	if p.PacksOnly() {
		return nil
	}
	var out []ReleaseRow
	for _, r := range p.Results {
		if r.OtherTitle {
			out = append(out, r)
		}
	}
	return out
}

// GrabURL is the download button's action, keeping a season search's
// filter and the open band.
func (p SearchPanel) GrabURL() string { return p.URL() + "/grab" + p.query(p.Filter, p.Others) }

// ReleaseRow is one interactive search result, Sonarr's columns: source,
// age, title, indexer, size, peers, languages, quality, score, rejections
// and the download button.
type ReleaseRow struct {
	GUID     string
	Protocol string
	// Age is "3 days", "5 hours" or "12 minutes"; "" when unpublished.
	Age     string
	Title   string
	InfoURL string
	Indexer string
	Size    int64
	// Peers is "seeders/leechers" for a torrent, "" otherwise.
	Peers     string
	Languages []string
	Quality   string
	// Group is the release group the parser read from the name, "" for a
	// release with none (our direct indexer's books).
	Group string
	Score int32
	// RankScore is the result's rank score (ReleaseDecision.score), which
	// orders the results, and ScoreParts what it is made of; 0 on a result
	// recorded before it, which shows Score alone.
	RankScore  int64
	ScoreParts []string
	Formats    []string
	Approved   bool
	// Rejections are the decision engine's reasons, each "reason" with
	// "(temporary)" for one that may pass later.
	Rejections []string
	// Override is whether grabbing it needs spec.override: a permanent
	// rejection. The button then asks first.
	Override bool
	// Grab is "" (not requested), "requested", "grabbed" or "failed";
	// GrabError the failure.
	Grab      string
	GrabError string
	// CoversSeason is a season search's pack: a release covering every
	// aired episode of the season (coversSeason), or one the parser read
	// as a season pack.
	CoversSeason bool
	// OtherTitle is a release for another title, in the collapsed band.
	OtherTitle bool
	// Parts is how many posted parts the result fetches and joins (a movie
	// released in parts, ReleaseInfo.Parts); 0 for one release.
	Parts int
}

// AudioNote is an item's audio languages as one short note: the dub it
// lacks and what the graft is doing (anime dual-audio spec §9), with a
// failure's reason as Title. Warn tones it as a problem.
type AudioNote struct {
	Text  string
	Title string
	Warn  bool
}
