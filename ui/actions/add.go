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

package actions

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/names"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// AddRequest is one Add New submission (docs/superpowers/specs/
// 2026-09-29-add-new-design.md; the non-video kinds since the 2026-11-10
// design §9.1). Title only names the object; the provider fills the item's
// metadata once it exists. Each option field is the kind's own spec field;
// one a kind does not have is ignored.
type AddRequest struct {
	Kind                mediakind.Kind
	Namespace           string
	Title               string
	ProviderID          string
	RootFolderRef       string
	QualityProfileRef   string
	Monitored           bool
	Monitor             string
	SearchOnAdd         bool
	MinimumAvailability string
	SeriesType          string
	SeasonFolder        bool
	SearchCutoffUnmet   bool
	MonitorNewItems     string
	// Source is a Comic's metadata source (comicvine, mangadex), which with
	// ProviderID -- the ComicVine volume id or the MangaDex manga UUID --
	// identifies the volume; every other kind ignores it.
	Source string
	// ComicKind is a Comic's spec.kind (comic, manga); empty takes the CRD
	// default.
	ComicKind string
	// Region is an Audiobook's Audible marketplace (spec.region); empty
	// takes the CRD default, us.
	Region string
	// AuthorRef is an Audiobook's spec.authorRef: the Author in Namespace
	// the hit's first author resolved to (2026-11-10 design D11, §5.6;
	// ui/add.go's audiobookAuthorRef, through the bound MetadataLookup and
	// the namespace's Authors by name). Empty links none; every other kind
	// ignores it.
	AuthorRef string
	// Folder pins an Artist's, an Author's or an Audiobook's spec.folder:
	// the item's folder under its root, relative to the root and taken as
	// written, as a root scan pins the folder it found the item in (the
	// 2026-11-10 non-video libraries design's D16). The Unmatched page's
	// confirmation of a folder the scan could not identify carries it (D20),
	// so the added item takes the folder its files are already in. Empty
	// pins nothing (the root's naming preset decides); an absolute path or
	// a "." or ".." component is ErrInvalid; every other kind ignores it.
	Folder string
	// Tags are an Artist's, an Author's or an Audiobook's spec.tags, which
	// select DelayProfiles and other tag-matched policy: the root folder's
	// defaults.tags, as a root scan and an import list give the items they
	// create (ui/add.go's rootDefaults), so an item the Unmatched page
	// confirms is matched as its siblings the scan created are (D20). Empty
	// sets none; every other kind ignores it.
	Tags []string
}

// AddableKinds are the kinds AddItem creates: the four library types of
// the 2026-09-29 design, and since the 2026-11-10 design (§9.1) a Comic,
// an Audiobook and a standalone Book.
var AddableKinds = []mediakind.Kind{
	mediakind.Movie, mediakind.Series, mediakind.Artist, mediakind.Author,
	mediakind.Comic, mediakind.Audiobook, mediakind.Book,
}

// AddItem adds the item req describes, asked of the data service
// (ADR-0028): the kind's message with the settings Add New gives it, named
// as import names it (pkg/names), so an item the UI adds and one a list or
// the rescan finds are one object. An item that already exists under that
// name is not an error: existed is true. The apiserver validates every
// enum; a request with no namespace, id, root folder or profile, a kind
// Add New does not add, an id that cannot key the kind, or a folder pin
// that cannot lie under the root is ErrInvalid and asks nothing.
func (a *Actions) AddItem(ctx context.Context, req AddRequest) (name string, existed bool, err error) {
	name, spec, err := buildItem(req)
	if err != nil {
		return "", false, err
	}
	var msg proto.Message
	switch req.Kind {
	case mediakind.Movie:
		msg = &pb.Movie{Id: name}
	case mediakind.Series:
		msg = &pb.Series{Id: name}
	case mediakind.Artist:
		msg = &pb.Artist{Id: name}
	case mediakind.Author:
		msg = &pb.Author{Id: name}
	case mediakind.Comic:
		msg = &pb.Comic{Id: name}
	case mediakind.Audiobook:
		msg = &pb.Audiobook{Id: name}
	case mediakind.Book:
		msg = &pb.Book{Id: name}
	}
	if _, err := setAll(msg.ProtoReflect(), "", spec); err != nil {
		return "", false, err
	}
	_, err = ask(ctx, a, "AddItem", func(d Data) Data { return d }, func(ctx context.Context, d Data) (proto.Message, error) {
		switch msg := msg.(type) {
		case *pb.Movie:
			return d.Movies.CreateMovie(ctx, &pb.CreateMovieRequest{Movie: msg})
		case *pb.Series:
			return d.Series.CreateSeries(ctx, &pb.CreateSeriesRequest{Series: msg})
		case *pb.Artist:
			return d.Artists.CreateArtist(ctx, &pb.CreateArtistRequest{Artist: msg})
		case *pb.Author:
			return d.Authors.CreateAuthor(ctx, &pb.CreateAuthorRequest{Author: msg})
		case *pb.Comic:
			return d.Comics.CreateComic(ctx, &pb.CreateComicRequest{Comic: msg})
		case *pb.Audiobook:
			return d.Audiobooks.CreateAudiobook(ctx, &pb.CreateAudiobookRequest{Audiobook: msg})
		case *pb.Book:
			return d.Books.CreateBook(ctx, &pb.CreateBookRequest{Book: msg})
		}
		return nil, fmt.Errorf("%w: %q is not a kind Add New adds", ErrInvalid, req.Kind)
	})
	if errors.Is(err, ErrConflict) {
		return name, true, nil
	}
	if err != nil {
		return "", false, err
	}
	logging.FromContext(ctx).Info("ui action: item added", "kind", req.Kind, "name", name)
	return name, false, nil
}

// Validate is what AddItem refuses before asking anything: a request with
// no namespace, id, root folder or profile, a kind Add New does not add,
// an id that cannot key the kind or a folder pin that cannot lie under the
// root, else nil. ui/add.go asks it before the work an add spends ahead of
// the write (an audiobook's author lookup, a gateway round trip), so a
// form that cannot be added is refused at once.
func Validate(req AddRequest) error {
	_, _, err := buildItem(req)
	return err
}

// buildItem is the item req describes: its name, and its settings by their
// names in the custom resource's spec, as [setAll] writes them into the
// kind's message.
func buildItem(req AddRequest) (string, map[string]any, error) {
	if req.Namespace == "" || req.ProviderID == "" || req.RootFolderRef == "" || req.QualityProfileRef == "" {
		return "", nil, fmt.Errorf("%w: an add needs a namespace, a provider id, a root folder and a quality profile", ErrInvalid)
	}
	folder, err := folderPin(req.Folder)
	if err != nil {
		return "", nil, err
	}
	// An empty source names no import list: added by hand.
	source := map[string]any{}
	common := func(spec map[string]any) map[string]any {
		spec["monitored"] = req.Monitored
		spec["qualityProfileRef"], spec["rootFolderRef"] = req.QualityProfileRef, req.RootFolderRef
		return spec
	}
	withFolder := func(spec map[string]any) map[string]any {
		if folder != nil {
			spec["folder"] = *folder
		}
		if len(req.Tags) > 0 {
			spec["tags"] = req.Tags
		}
		return spec
	}
	opt := func(spec map[string]any, key, value string) {
		if value != "" {
			spec[key] = value
		}
	}
	switch req.Kind {
	case mediakind.Movie:
		id, err := positiveID(req.ProviderID)
		if err != nil {
			return "", nil, err
		}
		spec := common(map[string]any{"tmdbID": id, "source": source})
		opt(spec, "minimumAvailability", req.MinimumAvailability)
		add := map[string]any{"searchForMovie": req.SearchOnAdd}
		opt(add, "monitor", req.Monitor)
		spec["addOptions"] = add
		return names.Movie(req.Title, id), spec, nil
	case mediakind.Series:
		id, err := positiveID(req.ProviderID)
		if err != nil {
			return "", nil, err
		}
		spec := common(map[string]any{"tvdbID": id, "source": source, "seasonFolder": req.SeasonFolder})
		opt(spec, "seriesType", req.SeriesType)
		opt(spec, "monitorNewItems", req.MonitorNewItems)
		add := map[string]any{"searchForMissing": req.SearchOnAdd, "searchForCutoffUnmet": req.SearchCutoffUnmet}
		opt(add, "monitor", req.Monitor)
		spec["addOptions"] = add
		return names.Series(req.Title, id), spec, nil
	case mediakind.Artist:
		spec := withFolder(common(map[string]any{"musicBrainzID": req.ProviderID, "source": source}))
		opt(spec, "monitorNewItems", req.MonitorNewItems)
		add := map[string]any{"searchForMissing": req.SearchOnAdd}
		opt(add, "monitor", req.Monitor)
		spec["addOptions"] = add
		return names.Artist(req.Title, req.ProviderID), spec, nil
	case mediakind.Author:
		spec := withFolder(common(map[string]any{
			"openLibraryID": req.ProviderID, "source": source,
			"metadataProfile": map[string]any{"allowedLanguages": []string{addedAuthorLanguage}},
		}))
		opt(spec, "monitorNewItems", req.MonitorNewItems)
		add := map[string]any{"searchForMissing": req.SearchOnAdd}
		opt(add, "monitor", req.Monitor)
		spec["addOptions"] = add
		return names.Author(req.Title, req.ProviderID), spec, nil
	case mediakind.Comic:
		if req.Source != comicVine && req.Source != mangaDex {
			return "", nil, fmt.Errorf("%w: %q is not a comic source (comicvine, mangadex)", ErrInvalid, req.Source)
		}
		spec := common(map[string]any{"source": req.Source, "sourceID": req.ProviderID, "addSource": source})
		opt(spec, "kind", req.ComicKind)
		switch req.MonitorNewItems {
		case monitorNewAll:
			spec["monitorNewIssues"] = true
		case monitorNewNone:
			spec["monitorNewIssues"] = false
		}
		add := map[string]any{"searchForMissing": req.SearchOnAdd}
		opt(add, "monitor", req.Monitor)
		spec["addOptions"] = add
		return names.Comic(req.Title, req.Source, req.ProviderID), spec, nil
	case mediakind.Audiobook:
		spec := withFolder(common(map[string]any{
			"asin": req.ProviderID, "source": source, "addOptions": map[string]any{"searchForMissing": req.SearchOnAdd},
		}))
		opt(spec, "region", req.Region)
		opt(spec, "authorRef", req.AuthorRef)
		return names.Audiobook(req.Title, req.ProviderID), spec, nil
	case mediakind.Book:
		// A standalone book (2026-11-10 design §9.3): no author, a root and
		// a profile of its own (the CRD's rule for a book without an
		// authorRef).
		if !openLibraryWorkID.MatchString(req.ProviderID) {
			return "", nil, fmt.Errorf("%w: %q is not an Open Library work key", ErrInvalid, req.ProviderID)
		}
		return names.Book(req.Title, req.ProviderID), common(map[string]any{"workID": req.ProviderID}), nil
	}
	return "", nil, fmt.Errorf("%w: %q is not a kind Add New adds", ErrInvalid, req.Kind)
}

// The words of the comic sources and the new-children modes, as the
// custom resources spell them.
const (
	comicVine      = "comicvine"
	mangaDex       = "mangadex"
	monitorNewAll  = "all"
	monitorNewNone = "none"
)

// folderPin is AddRequest.Folder as the spec.folder it pins: nil for an
// empty or blank one, else its value with the surrounding whitespace and
// any trailing "/" removed, every component kept as written (the pin names
// a folder on disk, which pkg/naming/catalogctx joins under the root
// without sanitizing). An absolute path, or a component that is blank or
// walks the tree ("." or ".."), is ErrInvalid, as catalogctx's join would
// refuse it: a pin outside the root names no folder of the item's.
func folderPin(folder string) (*string, error) {
	pin := strings.TrimRight(strings.TrimSpace(folder), "/")
	if pin == "" {
		return nil, nil
	}
	if strings.HasPrefix(pin, "/") {
		return nil, fmt.Errorf("%w: folder %q is absolute; it is relative to the root folder", ErrInvalid, folder)
	}
	for comp := range strings.SplitSeq(pin, "/") {
		if strings.TrimSpace(comp) == "" || comp == "." || comp == ".." {
			return nil, fmt.Errorf("%w: folder %q has a blank, \".\" or \"..\" component", ErrInvalid, folder)
		}
	}
	return &pin, nil
}

// openLibraryWorkID is BookSpec.workID's pattern, checked here so a hit
// that cannot key a Book is ErrInvalid before any request.
var openLibraryWorkID = regexp.MustCompile(`^OL[0-9]+W$`)

// addedAuthorLanguage is the one language an author added here lists works
// in (spec.metadataProfile.allowedLanguages): the MetadataProvider's
// default language, the one titles are fetched in. Open Library catalogues
// translations as works of their own -- Dostoevsky came in eleven languages
// -- and without it every one became a Book. An owner reading another
// language edits the author.
const addedAuthorLanguage = "en"

// positiveID parses a TMDB or TVDB id, which is a positive integer.
func positiveID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: %q is not a provider id", ErrInvalid, s)
	}
	return id, nil
}
