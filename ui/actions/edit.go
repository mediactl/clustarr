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
	"fmt"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// EditRequest is what the item page's Edit dialog saves (Radarr's Edit
// Movie, Sonarr's Edit Series; since the 2026-11-10 design §9.2-§9.5 the
// non-video kinds' own fields): the item's quality profile, whether it is
// monitored, and the fields each kind has. A field left at its zero value
// is not sent, so it keeps its value; a field set on a kind that does not
// have it refuses the request.
type EditRequest struct {
	// QualityProfileRef is the QualityProfile to rank the item against.
	// Required for every editable kind but a Book and an Album, whose
	// profile is an override of their author's or artist's and is sent only
	// when given.
	QualityProfileRef string
	// InheritProfile, on an Album, clears spec.qualityProfileRef so the
	// artist's profile applies again (the dialog's "Artist's" choice,
	// 2026-11-10 design §9.2). Set on any other kind, or beside a
	// QualityProfileRef, the request is refused.
	InheritProfile bool
	// Monitored, when set, is written too. A series switched on has its
	// seasons switched on with it, the specials left as they are set
	// (clustarr.v1.ItemService.SetItemMonitored).
	Monitored *bool
	// SeriesType is a series' spec.seriesType (standard, daily, anime);
	// empty leaves it. Set on any other kind, the request is refused.
	SeriesType string
	// AspectRatio is a series' spec.aspectRatio, the shape of picture it
	// is kept in (widescreen, fullscreen, any); empty leaves it. Set on
	// any other kind, the request is refused.
	AspectRatio string
	// AspectRatioFix is a series' spec.aspectRatioFix, what is done about
	// a file of another shape (replace, crop); empty leaves it. Set on any
	// other kind, the request is refused.
	AspectRatioFix string
	// MinimumAvailability is a movie's spec.minimumAvailability (tba,
	// announced, inCinemas, released); empty leaves it. Set on any other
	// kind, the request is refused.
	MinimumAvailability string
	// MonitorNewItems is an artist's spec.monitorNewItems (all, none, new)
	// or an author's (all, none); empty leaves it.
	MonitorNewItems string
	// MusicProfile, when set, is an artist's spec.metadataProfile: which
	// MusicBrainz release groups become Albums.
	MusicProfile *MusicProfile
	// BookProfile, when set, is an author's spec.metadataProfile: which
	// Open Library works become Books.
	BookProfile *BookProfile
	// ComicKind and SpecialVersion are a comic's spec.kind (comic, manga)
	// and spec.specialVersion (normal, tpb, oneShot, hardCover, omnibus,
	// volumeAsIssue); MonitorNewIssues, when set, its spec.monitorNewIssues.
	ComicKind        string
	SpecialVersion   string
	MonitorNewIssues *bool
	// Region is an audiobook's spec.region, an Audible marketplace.
	// AuthorRef and BookRef, when set, are its links to an Author and a
	// Book; an empty string clears one.
	Region    string
	AuthorRef *string
	BookRef   *string
	// RootFolderRef is a standalone book's spec.rootFolderRef, sent with
	// its QualityProfileRef (design §9.3: a standalone Book is editable --
	// profile, root, monitored), or a Series', which moves it to another
	// library: the root folder a Series is stored under decides whether it
	// is in TV or Anime, and its files follow it there (anime library
	// design, 2026-11-25, §3, §5). Empty leaves it.
	RootFolderRef string
	// AnyReleaseOk and ReleaseID are an album's release choice (design
	// §9.2: the album bar's Edit): spec.anyReleaseOk, whether a release of
	// the group other than the pinned one is taken when it is the best
	// match, and spec.releaseID, the MusicBrainz release pinned -- an empty
	// string clears the pin, so the manager chooses. Either set on any
	// other kind, the request is refused.
	AnyReleaseOk *bool
	ReleaseID    *string
}

// MusicProfile is an artist's spec.metadataProfile as the Edit dialog
// saves it: each list whole, since a merge patch replaces a list.
type MusicProfile struct {
	PrimaryTypes, SecondaryTypes, ReleaseStatuses []string
}

// BookProfile is an author's spec.metadataProfile as the Edit dialog
// saves it. MinPopularity, a quantity the dialog has no control for, is
// left as it is.
type BookProfile struct {
	AllowedLanguages                                                        []string
	SkipMissingDate, SkipMissingISBN, SkipPartsAndSets, SkipSeriesSecondary bool
	MinPages                                                                int32
}

// editables are the kinds with a quality profile in their spec: the ones
// the Edit dialog is for. An Episode or Issue ranks under its parent's
// profile and has no dialog; a Book carries an optional override of its
// author's -- a standalone book's own (2026-11-10 design §9.3) -- and an
// Album an optional override of its artist's beside its release choice
// (design §9.2, the album bar's Edit).
var editables = []mediakind.Kind{
	mediakind.Movie, mediakind.Series, mediakind.Artist,
	mediakind.Author, mediakind.Comic, mediakind.Audiobook, mediakind.Book,
	mediakind.Album,
}

// EditableKinds returns, sorted, every kind [EditItem] accepts.
func EditableKinds() []mediakind.Kind {
	kinds := slices.Clone(editables)
	slices.Sort(kinds)
	return kinds
}

// The enumerations the dialog's selects and checkboxes offer, as the CRDs
// spell them (api/catalog/v1alpha1); a value outside one is refused here
// rather than by the apiserver, so the message names the field.
var (
	seriesTypes           = []string{"standard", "daily", "anime"}
	aspectRatios          = []string{"widescreen", "fullscreen", "any"}
	aspectRatioFixes      = []string{"replace", "crop"}
	minimumAvailabilities = []string{"tba", "announced", "inCinemas", "released"}
	artistMonitorNew      = []string{"all", "none", "new"}
	authorMonitorNew      = []string{"all", "none"}
	comicKinds            = []string{"comic", "manga"}
	comicSpecialVersions  = []string{"normal", "tpb", "oneShot", "hardCover", "omnibus", "volumeAsIssue"}
	audiobookRegions      = []string{"us", "uk", "ca", "au", "de", "fr", "es", "in", "it", "jp"}
	// MusicBrainz's release-group types and statuses as
	// MusicMetadataProfile spells them (artist_types.go).
	musicPrimaryTypes   = []string{"album", "ep", "single", "broadcast", "other"}
	musicSecondaryTypes = []string{
		"studio", "compilation", "soundtrack", "spokenword", "interview", "audiobook", "live",
		"remix", "djMix", "mixtape", "demo", "audioDrama", "fieldRecording",
	}
	musicReleaseStatuses = []string{"official", "promotion", "bootleg", "pseudoRelease"}
)

// EditChoices are the enumerations the Edit dialog offers, exported so the
// dialog's selects and the action refuse the same values (ui/views reads
// them; TestEditDialogChoicesAreTheActions holds them equal).
type EditChoices struct {
	ArtistMonitorNew, AuthorMonitorNew, ComicKinds, ComicSpecialVersions, AudiobookRegions []string
	MusicPrimaryTypes, MusicSecondaryTypes, MusicReleaseStatuses                           []string
}

// Choices returns the Edit dialog's enumerations.
func Choices() EditChoices {
	return EditChoices{
		ArtistMonitorNew: slices.Clone(artistMonitorNew), AuthorMonitorNew: slices.Clone(authorMonitorNew),
		ComicKinds: slices.Clone(comicKinds), ComicSpecialVersions: slices.Clone(comicSpecialVersions),
		AudiobookRegions:  slices.Clone(audiobookRegions),
		MusicPrimaryTypes: slices.Clone(musicPrimaryTypes), MusicSecondaryTypes: slices.Clone(musicSecondaryTypes),
		MusicReleaseStatuses: slices.Clone(musicReleaseStatuses),
	}
}

// editSpec is what req names of the item's settings, each by its name in
// the custom resource's spec (a nil clears it), checked against the kind
// that has it and the values its CRD takes.
func editSpec(kind mediakind.Kind, req EditRequest) (map[string]any, error) {
	if !slices.Contains(editables, kind) {
		return nil, fmt.Errorf("%w: a %s has no quality profile of its own", ErrInvalid, kind)
	}
	spec := map[string]any{}
	switch {
	case req.InheritProfile && (kind != mediakind.Album || req.QualityProfileRef != ""):
		return nil, fmt.Errorf("%w: only an album's profile is inherited, and not beside a profile of its own", ErrInvalid)
	case req.InheritProfile:
		spec["qualityProfileRef"] = nil // a merge patch's null removes the override
	case req.QualityProfileRef != "":
		spec["qualityProfileRef"] = req.QualityProfileRef
	case kind != mediakind.Book && kind != mediakind.Album:
		return nil, fmt.Errorf("%w: a quality profile is required", ErrInvalid)
	}
	if req.Monitored != nil {
		spec["monitored"] = *req.Monitored
	}
	// one is "field, its kind, its allowed values": set on another kind or
	// outside the values, the request is refused.
	type enumField struct {
		name, value string
		kind        mediakind.Kind
		allowed     []string
	}
	for _, f := range []enumField{
		{"seriesType", req.SeriesType, mediakind.Series, seriesTypes},
		{"aspectRatio", req.AspectRatio, mediakind.Series, aspectRatios},
		{"aspectRatioFix", req.AspectRatioFix, mediakind.Series, aspectRatioFixes},
		{"minimumAvailability", req.MinimumAvailability, mediakind.Movie, minimumAvailabilities},
		{"kind", req.ComicKind, mediakind.Comic, comicKinds},
		{"specialVersion", req.SpecialVersion, mediakind.Comic, comicSpecialVersions},
		{"region", req.Region, mediakind.Audiobook, audiobookRegions},
	} {
		if f.value == "" {
			continue
		}
		if kind != f.kind || !slices.Contains(f.allowed, f.value) {
			return nil, fmt.Errorf("%w: %s %q on a %s", ErrInvalid, f.name, f.value, kind)
		}
		spec[f.name] = f.value
	}
	if req.MonitorNewItems != "" {
		allowed := map[mediakind.Kind][]string{mediakind.Artist: artistMonitorNew, mediakind.Author: authorMonitorNew}[kind]
		if !slices.Contains(allowed, req.MonitorNewItems) {
			return nil, fmt.Errorf("%w: monitorNewItems %q on a %s", ErrInvalid, req.MonitorNewItems, kind)
		}
		spec["monitorNewItems"] = req.MonitorNewItems
	}
	if req.MusicProfile != nil {
		if kind != mediakind.Artist {
			return nil, fmt.Errorf("%w: a music metadata profile on a %s", ErrInvalid, kind)
		}
		mp := map[string]any{}
		for _, l := range []struct {
			name    string
			values  []string
			allowed []string
		}{
			{"primaryTypes", req.MusicProfile.PrimaryTypes, musicPrimaryTypes},
			{"secondaryTypes", req.MusicProfile.SecondaryTypes, musicSecondaryTypes},
			{"releaseStatuses", req.MusicProfile.ReleaseStatuses, musicReleaseStatuses},
		} {
			values := cleanList(l.values)
			// An empty list would let no release group through, which no
			// one means by unticking everything.
			if len(values) == 0 {
				return nil, fmt.Errorf("%w: at least one of metadataProfile.%s", ErrInvalid, l.name)
			}
			for _, v := range values {
				if !slices.Contains(l.allowed, v) {
					return nil, fmt.Errorf("%w: metadataProfile.%s %q", ErrInvalid, l.name, v)
				}
			}
			mp[l.name] = values
		}
		spec["metadataProfile"] = mp
	}
	if req.BookProfile != nil {
		if kind != mediakind.Author {
			return nil, fmt.Errorf("%w: a book metadata profile on a %s", ErrInvalid, kind)
		}
		if req.BookProfile.MinPages < 0 {
			return nil, fmt.Errorf("%w: metadataProfile.minPages %d", ErrInvalid, req.BookProfile.MinPages)
		}
		mp := map[string]any{
			"skipMissingDate": req.BookProfile.SkipMissingDate, "skipMissingISBN": req.BookProfile.SkipMissingISBN,
			"skipPartsAndSets": req.BookProfile.SkipPartsAndSets, "skipSeriesSecondary": req.BookProfile.SkipSeriesSecondary,
			"minPages": req.BookProfile.MinPages,
		}
		// No language is "every language", which a merge patch spells as
		// null: an empty list would be kept as a list.
		if langs := cleanList(req.BookProfile.AllowedLanguages); len(langs) > 0 {
			mp["allowedLanguages"] = langs
		} else {
			mp["allowedLanguages"] = nil
		}
		spec["metadataProfile"] = mp
	}
	if req.MonitorNewIssues != nil {
		if kind != mediakind.Comic {
			return nil, fmt.Errorf("%w: monitorNewIssues on a %s", ErrInvalid, kind)
		}
		spec["monitorNewIssues"] = *req.MonitorNewIssues
	}
	for _, ref := range []struct {
		name  string
		value *string
	}{{"authorRef", req.AuthorRef}, {"bookRef", req.BookRef}} {
		if ref.value == nil {
			continue
		}
		if kind != mediakind.Audiobook {
			return nil, fmt.Errorf("%w: %s on a %s", ErrInvalid, ref.name, kind)
		}
		if *ref.value == "" {
			spec[ref.name] = nil // a merge patch's null removes the link
		} else {
			spec[ref.name] = *ref.value
		}
	}
	if req.RootFolderRef != "" {
		if kind != mediakind.Book && kind != mediakind.Series {
			return nil, fmt.Errorf("%w: a root folder on a %s; only a standalone book's and a series' are edited", ErrInvalid, kind)
		}
		spec["rootFolderRef"] = req.RootFolderRef
	}
	if req.AnyReleaseOk != nil {
		if kind != mediakind.Album {
			return nil, fmt.Errorf("%w: anyReleaseOk on a %s", ErrInvalid, kind)
		}
		spec["anyReleaseOk"] = *req.AnyReleaseOk
	}
	if req.ReleaseID != nil {
		if kind != mediakind.Album {
			return nil, fmt.Errorf("%w: a release pin on a %s", ErrInvalid, kind)
		}
		if *req.ReleaseID == "" {
			spec["releaseID"] = nil // a merge patch's null removes the pin
		} else {
			spec["releaseID"] = *req.ReleaseID
		}
	}
	if len(spec) == 0 {
		return nil, fmt.Errorf("%w: nothing to edit", ErrInvalid)
	}
	return spec, nil
}

// cleanList trims each value and drops the empty ones (a form's unticked
// group posts nothing, a hidden marker posts "") and duplicates, keeping
// the order given.
func cleanList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// EditItem saves the Edit dialog: one update of the item kind/name asked
// of the data service, of the settings req names and no other -- a field
// req leaves empty is not sent, so it keeps its value. A series switched
// on is switched on with its seasons, asked once its other settings are
// saved. A missing item is [ErrNotFound]; nothing is ever created.
func (a *Actions) EditItem(ctx context.Context, kind mediakind.Kind, name string, req EditRequest) error {
	if name == "" {
		return fmt.Errorf("%w: need a name", ErrInvalid)
	}
	spec, err := editSpec(kind, req)
	if err != nil {
		return err
	}
	seasons := kind == mediakind.Series && req.Monitored != nil && *req.Monitored
	if seasons {
		delete(spec, "monitored")
	}
	if len(spec) > 0 {
		if err := a.update(ctx, kind, name, spec); err != nil {
			return err
		}
	}
	if seasons {
		if _, err := ask(ctx, a, "EditItem", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.SetItemMonitoredResponse, error) {
			return c.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: pb.MediaKind_MEDIA_KIND_SERIES, Id: name, Monitored: true})
		}); err != nil {
			return err
		}
	}
	logging.FromContext(ctx).Info("ui action: item edited", "kind", kind, "item", name, "qualityProfile", req.QualityProfileRef)
	return nil
}

// update asks the data service for the update spec describes: the item's
// message with those settings in it, and a mask naming each -- a part of
// a setting that is a message by its part, so the rest of it is kept.
func (a *Actions) update(ctx context.Context, kind mediakind.Kind, name string, spec map[string]any) error {
	var msg proto.Message
	switch kind {
	case mediakind.Movie:
		msg = &pb.Movie{Id: name}
	case mediakind.Series:
		msg = &pb.Series{Id: name}
	case mediakind.Artist:
		msg = &pb.Artist{Id: name}
	case mediakind.Album:
		msg = &pb.Album{Id: name}
	case mediakind.Author:
		msg = &pb.Author{Id: name}
	case mediakind.Book:
		msg = &pb.Book{Id: name}
	case mediakind.Audiobook:
		msg = &pb.Audiobook{Id: name}
	case mediakind.Comic:
		msg = &pb.Comic{Id: name}
	default:
		return fmt.Errorf("%w: a %s is not edited", ErrInvalid, kind)
	}
	mask, err := setAll(msg.ProtoReflect(), "", spec)
	if err != nil {
		return err
	}
	slices.Sort(mask)
	m := only(mask...)
	_, err = ask(ctx, a, "EditItem", func(d Data) Data { return d }, func(ctx context.Context, d Data) (proto.Message, error) {
		switch msg := msg.(type) {
		case *pb.Movie:
			return d.Movies.UpdateMovie(ctx, &pb.UpdateMovieRequest{Movie: msg, UpdateMask: m})
		case *pb.Series:
			return d.Series.UpdateSeries(ctx, &pb.UpdateSeriesRequest{Series: msg, UpdateMask: m})
		case *pb.Artist:
			return d.Artists.UpdateArtist(ctx, &pb.UpdateArtistRequest{Artist: msg, UpdateMask: m})
		case *pb.Album:
			return d.Albums.UpdateAlbum(ctx, &pb.UpdateAlbumRequest{Album: msg, UpdateMask: m})
		case *pb.Author:
			return d.Authors.UpdateAuthor(ctx, &pb.UpdateAuthorRequest{Author: msg, UpdateMask: m})
		case *pb.Book:
			return d.Books.UpdateBook(ctx, &pb.UpdateBookRequest{Book: msg, UpdateMask: m})
		case *pb.Audiobook:
			return d.Audiobooks.UpdateAudiobook(ctx, &pb.UpdateAudiobookRequest{Audiobook: msg, UpdateMask: m})
		case *pb.Comic:
			return d.Comics.UpdateComic(ctx, &pb.UpdateComicRequest{Comic: msg, UpdateMask: m})
		}
		return nil, fmt.Errorf("%w: a %s is not edited", ErrInvalid, kind)
	})
	return err
}

// setAll sets on m each setting of spec, by its name in the custom
// resource (a reference's name less its "Ref"), and answers the mask
// naming them: a setting that is a map of parts is named by its parts.
func setAll(m protoreflect.Message, prefix string, spec map[string]any) ([]string, error) {
	var mask []string
	for key, value := range spec {
		name := fieldName(key)
		fd := m.Descriptor().Fields().ByName(protoreflect.Name(name))
		if fd == nil {
			return nil, fmt.Errorf("actions: a %s has no %s", m.Descriptor().Name(), name)
		}
		if parts, ok := value.(map[string]any); ok {
			inner, err := setAll(m.Mutable(fd).Message(), prefix+name+".", parts)
			if err != nil {
				return nil, err
			}
			mask = append(mask, inner...)
			continue
		}
		mask = append(mask, prefix+name)
		if err := setField(m, fd, value); err != nil {
			return nil, err
		}
	}
	return mask, nil
}

// setField sets fd of m to value: a nil leaves it unset, which the update
// its mask names reads as cleared.
func setField(m protoreflect.Message, fd protoreflect.FieldDescriptor, value any) error {
	switch v := value.(type) {
	case nil:
		return nil
	case []string:
		list := m.Mutable(fd).List()
		for _, s := range v {
			list.Append(protoreflect.ValueOfString(s))
		}
		return nil
	case bool:
		m.Set(fd, protoreflect.ValueOfBool(v))
		return nil
	case int32:
		m.Set(fd, protoreflect.ValueOfInt32(v))
		return nil
	case int64:
		m.Set(fd, protoreflect.ValueOfInt64(v))
		return nil
	case string:
		if fd.Kind() != protoreflect.EnumKind {
			m.Set(fd, protoreflect.ValueOfString(v))
			return nil
		}
		n, ok := enumValue(fd.Enum(), v)
		if !ok {
			return fmt.Errorf("%w: %s %q", ErrInvalid, fd.Name(), v)
		}
		m.Set(fd, protoreflect.ValueOfEnum(n))
		return nil
	}
	return fmt.Errorf("actions: %s: a %T is no setting's value", fd.Name(), value)
}

// fieldName is the name of a message's field for a custom resource's
// setting: "qualityProfileRef" is quality_profile, "releaseID" release_id,
// "skipMissingISBN" skip_missing_isbn.
func fieldName(key string) string {
	var b strings.Builder
	for i, r := range key {
		if unicode.IsUpper(r) && i > 0 && !unicode.IsUpper(rune(key[i-1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.TrimSuffix(b.String(), "_ref")
}

// enumValue is the value of e a custom resource spells word ("inCinemas"
// is MINIMUM_AVAILABILITY_IN_CINEMAS), false for none.
func enumValue(e protoreflect.EnumDescriptor, word string) (protoreflect.EnumNumber, bool) {
	prefix := strings.TrimSuffix(string(e.Values().ByNumber(0).Name()), "UNSPECIFIED")
	v := e.Values().ByName(protoreflect.Name(prefix + strings.ToUpper(fieldName(word))))
	if v == nil {
		return 0, false
	}
	return v.Number(), true
}
