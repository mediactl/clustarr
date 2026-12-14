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

package scanapply

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/app/import/mediafilespec"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/names"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/release"
)

// createName is the name a proposed item takes: names.Movie, names.Series,
// names.Artist, names.Author or names.Audiobook of its title and provider
// id, the name an import list and Add New give it too. The agent's proposed
// name is never trusted.
func createName(c *schema.ItemCreate) string {
	switch commonv1.MediaKind(c.Kind) {
	case commonv1.MediaKindMovie:
		return names.Movie(c.Title, c.TmdbID)
	case commonv1.MediaKindSeries:
		return names.Series(c.Title, c.TvdbID)
	case commonv1.MediaKindArtist:
		return names.Artist(c.Title, c.MusicBrainzID)
	case commonv1.MediaKindAuthor:
		return names.Author(c.Title, c.OpenLibraryID)
	case commonv1.MediaKindAudiobook:
		return names.Audiobook(c.Title, c.ASIN)
	case commonv1.MediaKindAlbum:
		return names.Album(c.ArtistRef, c.ReleaseGroupID)
	}
	return c.Name
}

// ensureItem creates the Movie, Series, Artist, Author or Audiobook a
// scan's attribution proposes, when absent (P36, P39; the three containers
// since the 2026-11-10 non-video libraries design's D16, a root scan
// creating them from their folders). ok is false when it refused, listing
// the file as unmatched -- or, for an artist or author, its folder
// (Folder, D16: the walk counted the folder's files as awaiting the item's
// children, so its proposing file is not listed beside them): an
// ImportExclusion names the provider id (P37: a TMDB, TheTVDB, MusicBrainz
// artist, Open Library author or ASIN id, keyed as librarydelete writes
// the item's exclusion); the root folder sets no default qualityProfileRef,
// which a new item requires (P38); an object of that name exists with
// another provider id, which is never overwritten (nameCollision), or with
// the same id under another root folder, whose files are never attributed
// from this one (otherRootFolder, smoke finding O4). created is true when
// this call created it; an item already there with the same id is used as
// it is, never re-applied -- one observation at a time per item (creates),
// so two parts of one audiobook never both create it.
//
// A proposal whose folder does not hold the observed path names the item
// the walk proposed from another folder of the same identity (a second
// copy of an audiobook: every file of a proposed audiobook carries the
// first folder's create): it is used when it exists, refused as the first
// folder's was, and otherwise deferred (reobserve) -- never created pinned
// to a folder this observation did not see, and never dead-lettered.
func (a *Applier) ensureItem(
	ctx context.Context, obs schema.ScanObservation, root *catalogv1alpha1.RootFolder, c *schema.ItemCreate,
	rel string, t *tally,
) (ok, created bool, err error) {
	ns := obs.Scan.Namespace
	name := createName(c)
	var (
		provider, id string
		obj          client.Object
		idOf, rootOf func() string
		albumArtist  catalogv1alpha1.Artist
	)
	switch commonv1.MediaKind(c.Kind) {
	case commonv1.MediaKindMovie:
		if c.TmdbID <= 0 {
			return false, false, fmt.Errorf("%w: a movie proposal without a TMDB id", errMalformed)
		}
		provider, id = catalogv1alpha1.ExclusionIDKeyTMDB, strconv.FormatInt(c.TmdbID, 10)
		m := &catalogv1alpha1.Movie{}
		obj, idOf = m, func() string { return strconv.FormatInt(m.Spec.TmdbID, 10) }
		rootOf = func() string { return m.Spec.RootFolderRef }
	case commonv1.MediaKindSeries:
		if c.TvdbID <= 0 {
			return false, false, fmt.Errorf("%w: a series proposal without a TheTVDB id", errMalformed)
		}
		provider, id = catalogv1alpha1.ExclusionIDKeyTVDB, strconv.FormatInt(c.TvdbID, 10)
		s := &catalogv1alpha1.Series{}
		obj, idOf = s, func() string { return strconv.FormatInt(s.Spec.TvdbID, 10) }
		rootOf = func() string { return s.Spec.RootFolderRef }
	case commonv1.MediaKindArtist:
		if c.MusicBrainzID == "" {
			return false, false, fmt.Errorf("%w: an artist proposal without a MusicBrainz id", errMalformed)
		}
		provider, id = catalogv1alpha1.ExclusionIDKeyMusicBrainz, c.MusicBrainzID
		ar := &catalogv1alpha1.Artist{}
		obj, idOf = ar, func() string { return ar.Spec.MusicBrainzID }
		rootOf = func() string { return ar.Spec.RootFolderRef }
	case commonv1.MediaKindAuthor:
		if !openLibraryAuthorID.MatchString(c.OpenLibraryID) {
			return false, false, fmt.Errorf("%w: an author proposal without an Open Library author id (%q)", errMalformed, c.OpenLibraryID)
		}
		provider, id = catalogv1alpha1.ExclusionIDKeyOpenLibrary, c.OpenLibraryID
		au := &catalogv1alpha1.Author{}
		obj, idOf = au, func() string { return au.Spec.OpenLibraryID }
		rootOf = func() string { return au.Spec.RootFolderRef }
	case commonv1.MediaKindAudiobook:
		if c.ASIN == "" {
			return false, false, fmt.Errorf("%w: an audiobook proposal without an ASIN", errMalformed)
		}
		provider, id = catalogv1alpha1.ExclusionIDKeyASIN, c.ASIN
		ab := &catalogv1alpha1.Audiobook{}
		obj, idOf = ab, func() string { return ab.Spec.ASIN }
		rootOf = func() string { return ab.Spec.RootFolderRef }
	case commonv1.MediaKindAlbum:
		// An album a file's tags name, which its artist's profile does not
		// list (tagAlbum): the Artist must exist under this root, and owns it.
		if c.ReleaseGroupID == "" || c.ArtistRef == "" {
			return false, false, fmt.Errorf("%w: an album proposal without its release group and artist", errMalformed)
		}
		provider, id = catalogv1alpha1.ExclusionIDKeyMusicBrainz, c.ReleaseGroupID
		al := &catalogv1alpha1.Album{}
		obj, idOf = al, func() string { return al.Spec.ReleaseGroupID }
		switch err := a.apiReader().Get(ctx, types.NamespacedName{Namespace: ns, Name: c.ArtistRef}, &albumArtist); {
		case apierrors.IsNotFound(err):
			t.unmatched(root, rel, CodeNoItem, fmt.Sprintf(
				"the album its tags name, release group %s, is an album of artist %s, which is gone", c.ReleaseGroupID, c.ArtistRef),
				[]string{c.ArtistRef}, a.now())
			return false, false, nil
		case err != nil:
			return false, false, fmt.Errorf("scanapply: get artist %s: %w", c.ArtistRef, err)
		}
		rootOf = func() string { return albumArtist.Spec.RootFolderRef }
		if itemRoot := rootOf(); itemRoot != root.Name {
			a.otherRootFolder(t, root, rel, commonv1.MediaRef{Kind: commonv1.MediaKindArtist, Name: c.ArtistRef}, itemRoot)
			return false, false, nil
		}
	default:
		return false, false, fmt.Errorf("%w: a %q proposal; scans create movies, series, artists, authors, audiobooks "+
			"and albums only", errMalformed, c.Kind)
	}
	folder, folderErr := createFolder(c, rel)
	elsewhere := errors.Is(folderErr, errFolderElsewhere)
	if folderErr != nil && !elsewhere {
		return false, false, folderErr
	}
	refuse := refusal(a, t, root, commonv1.MediaKind(c.Kind), rel, folder, elsewhere)

	unlock, err := a.creates.lock(ctx, ns+"/"+c.Kind+"/"+name)
	if err != nil {
		return false, false, err
	}
	defer unlock()

	// An existing object is read fresh: one created since the walk read its
	// cache -- or by another observation a moment ago -- is used, never
	// overwritten.
	switch err := a.apiReader().Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj); {
	case err == nil:
		if got := idOf(); got != id {
			refuse.list(CodeNameCollision, fmt.Sprintf(
				"the %s names %s id %s, but %s %s exists with %s id %s; it is never overwritten",
				refuse.subject, provider, id, c.Kind, name, provider, got), []string{name})
			return false, false, nil
		}
		if itemRoot := rootOf(); itemRoot != root.Name {
			ref := commonv1.MediaRef{Kind: commonv1.MediaKind(c.Kind), Name: name}
			refuse.list(CodeOtherRootFolder, otherRootReason(refuse.subject, root, ref, itemRoot), []string{name})
			return false, false, nil
		}
		return true, false, nil
	case !apierrors.IsNotFound(err):
		return false, false, fmt.Errorf("scanapply: get %s %s: %w", c.Kind, name, err)
	}

	// No object has the proposal's name; the item may still exist under
	// another. A name is the item's title when it was added and its
	// provider id, and a title changes: Panty & Stocking with Garterbelt was
	// added as "New Panty & Stocking with Garterbelt", moved to another root
	// folder, and a scan of the folder it left proposed TheTVDB id 188551
	// under today's title -- no object by that name, so a second Series was
	// created, which re-downloaded what the first held and left Plex two
	// shows it could not refresh (talos, 2026-11-26). The id is the
	// identity: an item that carries it is the item, wherever it is stored
	// and whatever it is named, and the file is listed against it.
	if other, otherRoot, found, err := a.sameItem(ctx, ns, commonv1.MediaKind(c.Kind), id, name); err != nil {
		return false, false, err
	} else if found {
		ref := commonv1.MediaRef{Kind: commonv1.MediaKind(c.Kind), Name: other}
		if otherRoot != root.Name {
			refuse.list(CodeOtherRootFolder, otherRootReason(refuse.subject, root, ref, otherRoot), []string{other})
			return false, false, nil
		}
		refuse.list(CodeItemExists, fmt.Sprintf(
			"the %s names %s id %s, which %s %s already is, under the name it was added by; it is not created a second time",
			refuse.subject, provider, id, c.Kind, other), []string{other})
		return false, false, nil
	}

	if ex, excluded, err := a.excluded(ctx, provider, id); err != nil {
		return false, false, err
	} else if excluded {
		refuse.list(CodeExcluded, fmt.Sprintf(
			"excluded: the %s names %s id %s, which import exclusion %s/%s keeps out",
			refuse.subject, provider, id, ex.Namespace, ex.Name), nil)
		return false, false, nil
	}
	profile := root.Spec.Defaults.QualityProfileRef
	if profile == "" && commonv1.MediaKind(c.Kind) != commonv1.MediaKindAlbum {
		refuse.list(CodeNoQualityProfile, fmt.Sprintf(
			"root folder %q sets no default qualityProfileRef, which a new %s requires", root.Name, c.Kind), nil)
		return false, false, nil
	}
	if elsewhere {
		// The folder that proposed the item has not created it (yet): walk
		// this file's folder again, by when that folder's create has landed
		// and the walk finds the item -- or, if it never does, proposes the
		// item from this folder.
		logging.FromContext(ctx).Info("scanapply: a file proposes an item from another folder, which does not exist yet; "+
			"re-observing its folder", "kind", c.Kind, "item", name, "folder", c.Folder, "path", obs.Path)
		return false, false, a.reobserve(ctx, obs, root, t)
	}

	if err := a.pace(ctx, types.UID(ns+"/"+c.Kind+"/"+name)); err != nil {
		return false, false, err
	}
	switch commonv1.MediaKind(c.Kind) {
	case commonv1.MediaKindMovie:
		err = a.applyMovie(ctx, ns, name, c.TmdbID, profile, root.Name)
	case commonv1.MediaKindSeries:
		err = a.applySeries(ctx, ns, name, c.TvdbID, profile, root.Name, folder)
	case commonv1.MediaKindArtist:
		err = a.applyArtist(ctx, ns, name, c.MusicBrainzID, root, folder)
	case commonv1.MediaKindAuthor:
		err = a.applyAuthor(ctx, ns, name, c.OpenLibraryID, root, folder)
	case commonv1.MediaKindAudiobook:
		err = a.applyAudiobook(ctx, ns, name, c, root, folder)
	case commonv1.MediaKindAlbum:
		err = a.applyAlbum(ctx, ns, name, c, &albumArtist)
	}
	if err != nil {
		return false, false, err
	}
	t.ItemsCreated++
	logging.FromContext(ctx).Info("scanapply: created an item a scanned file names", "kind", c.Kind, "item", name, provider, id)
	return true, true, nil
}

// createRefusal lists a refused create: the file, or for an artist or
// author its folder (unmatchedFolder), saying which (subject).
type createRefusal struct {
	a       *Applier
	t       *tally
	root    *catalogv1alpha1.RootFolder
	path    string
	folder  bool
	subject string
}

// refusal is how ensureItem lists a refusal of kind's create for the file
// at rel: an artist's or author's folder (folder, else the path's first
// segment when the proposal's folder is another's), anything else the file.
func refusal(
	a *Applier, t *tally, root *catalogv1alpha1.RootFolder, kind commonv1.MediaKind, rel, folder string, elsewhere bool,
) createRefusal {
	switch kind {
	case commonv1.MediaKindArtist, commonv1.MediaKindAuthor:
		if elsewhere || folder == "" {
			folder = seriesFolder(rel)
		}
		return createRefusal{a: a, t: t, root: root, path: folder, folder: true, subject: "folder"}
	}
	return createRefusal{a: a, t: t, root: root, path: rel, subject: "file"}
}

func (r createRefusal) list(code, reason string, candidates []string) {
	if r.folder {
		r.t.unmatchedFolder(r.root, r.path, code, reason, candidates, r.a.now())
		return
	}
	r.t.unmatched(r.root, r.path, code, reason, candidates, r.a.now())
}

// openLibraryAuthorID is AuthorSpec.openLibraryID's pattern, checked here
// so a proposal that cannot key an Author is dead-lettered as malformed
// rather than refused by the apiserver at the apply.
var openLibraryAuthorID = regexp.MustCompile(`^OL[0-9]+A$`)

// seriesFolder is the folder a scanned series is pinned to: the first
// segment of the file's path under the root folder, the folder whose
// TheTVDB id named it.
func seriesFolder(rel string) string {
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return first
}

// errFolderElsewhere: a proposal's folder does not hold the observed path
// (ensureItem: another folder's proposal of the same item). Not malformed.
var errFolderElsewhere = errors.New("scanapply: the proposal's folder does not hold the observed path")

// createFolder is the folder, relative to the root, a proposed item is
// pinned to (spec.folder), so its status.path is the folder its files are
// already in: none for a movie (the scan pins no movie's folder); a
// series' first segment (seriesFolder); an artist's or author's the
// proposal's Folder, the folder the scan resolved, else the path's first
// segment; an audiobook's the proposal's Folder ("<author>/<title>"), else
// the path's first two segments when a file lies below them. A Folder that
// is absolute or climbs out of the root is malformed; one the observed path
// does not lie in is errFolderElsewhere, with the Folder as the result.
func createFolder(c *schema.ItemCreate, rel string) (string, error) {
	rel = filepath.ToSlash(rel)
	switch commonv1.MediaKind(c.Kind) {
	case commonv1.MediaKindMovie, commonv1.MediaKindAlbum:
		return "", nil
	case commonv1.MediaKindSeries:
		return seriesFolder(rel), nil
	}
	if c.Folder == "" {
		segs := strings.Split(rel, "/")
		switch {
		case commonv1.MediaKind(c.Kind) != commonv1.MediaKindAudiobook:
			return segs[0], nil
		case len(segs) >= 3:
			return segs[0] + "/" + segs[1], nil
		}
		return "", nil
	}
	folder := path.Clean(filepath.ToSlash(c.Folder))
	if path.IsAbs(folder) || folder == "." || folder == ".." || strings.HasPrefix(folder, "../") {
		return "", fmt.Errorf("%w: a %s proposal's folder %q is not a folder under the root", errMalformed, c.Kind, c.Folder)
	}
	if rel != folder && !strings.HasPrefix(rel, folder+"/") {
		return folder, fmt.Errorf("%w: a %s proposal's folder %q, path %q", errFolderElsewhere, c.Kind, c.Folder, rel)
	}
	return folder, nil
}

// sameItem finds the item of kind that carries the provider id under a
// name other than name: its name and the root folder it is stored under.
// It reads the manager's cache -- every item of the kind, once per proposed
// create, which is rare -- so an item created a moment ago under another
// name is the one case it can miss. An Album is its Artist's and is not
// looked for.
func (a *Applier) sameItem(ctx context.Context, ns string, kind commonv1.MediaKind, id, name string) (other, root string, found bool, err error) {
	in := client.InNamespace(ns)
	var hits [][2]string
	add := func(n, r string) {
		if n != name {
			hits = append(hits, [2]string{n, r})
		}
	}
	switch kind {
	case commonv1.MediaKindMovie:
		var l catalogv1alpha1.MovieList
		if err = a.reader().List(ctx, &l, in); err == nil {
			for i := range l.Items {
				if strconv.FormatInt(l.Items[i].Spec.TmdbID, 10) == id {
					add(l.Items[i].Name, l.Items[i].Spec.RootFolderRef)
				}
			}
		}
	case commonv1.MediaKindSeries:
		var l catalogv1alpha1.SeriesList
		if err = a.reader().List(ctx, &l, in); err == nil {
			for i := range l.Items {
				if strconv.FormatInt(l.Items[i].Spec.TvdbID, 10) == id {
					add(l.Items[i].Name, l.Items[i].Spec.RootFolderRef)
				}
			}
		}
	case commonv1.MediaKindArtist:
		var l catalogv1alpha1.ArtistList
		if err = a.reader().List(ctx, &l, in); err == nil {
			for i := range l.Items {
				if l.Items[i].Spec.MusicBrainzID == id {
					add(l.Items[i].Name, l.Items[i].Spec.RootFolderRef)
				}
			}
		}
	case commonv1.MediaKindAuthor:
		var l catalogv1alpha1.AuthorList
		if err = a.reader().List(ctx, &l, in); err == nil {
			for i := range l.Items {
				if l.Items[i].Spec.OpenLibraryID == id {
					add(l.Items[i].Name, l.Items[i].Spec.RootFolderRef)
				}
			}
		}
	case commonv1.MediaKindAudiobook:
		var l catalogv1alpha1.AudiobookList
		if err = a.reader().List(ctx, &l, in); err == nil {
			for i := range l.Items {
				if l.Items[i].Spec.ASIN == id {
					add(l.Items[i].Name, l.Items[i].Spec.RootFolderRef)
				}
			}
		}
	}
	if err != nil {
		return "", "", false, fmt.Errorf("scanapply: list every %s for one carrying id %s: %w", kind, id, err)
	}
	if len(hits) == 0 {
		return "", "", false, nil
	}
	slices.SortFunc(hits, func(x, y [2]string) int { return strings.Compare(x[0], y[0]) })
	return hits[0][0], hits[0][1], true, nil
}

// monitoredByDefault is the root's defaults.monitored, true when unset (the
// CRD's default, which a RootFolder created from Go may not carry).
func monitoredByDefault(d catalogv1alpha1.RootDefaults) bool {
	return d.Monitored == nil || *d.Monitored
}

// childrenMonitoredByDefault is whether a container a scan creates under
// the root starts with its children monitored (addOptions.monitor all) or
// none (owner, 2026-11-28: "new albums start unmonitored so you can opt in
// one at a time"): a root not monitored by default wants nothing until a
// person opts in, album by album, so its containers' children start off
// as well. Until then every album of an unmonitored artist was created
// monitored, gated only by the artist, and monitoring the artist to get
// one album wanted its whole discography.
func childrenMonitoredByDefault(d catalogv1alpha1.RootDefaults) bool {
	return monitoredByDefault(d)
}

// applyArtist creates the Artist a scan found by its folder (D16), under
// import-worker: pinned to the folder its files are in (spec.folder), with
// the root's defaults -- qualityProfileRef, monitored, monitorNewItems when
// set and tags -- its albums monitored as the root is by default
// (addOptions.monitor all, or none under a root not monitored by default:
// [childrenMonitoredByDefault]) and no add-time search, so a scan never
// starts a search storm. metadataProfile is sent empty so
// the apiserver defaults its types and statuses (album and ep, studio,
// official): its nested defaults apply only to an object that is present,
// and an Artist without them lists no album at all.
func (a *Applier) applyArtist(ctx context.Context, ns, name, mbid string, root *catalogv1alpha1.RootFolder, folder string) error {
	d := root.Spec.Defaults
	spec := catalogac.ArtistSpec().
		WithMusicBrainzID(mbid).
		WithMonitored(monitoredByDefault(d)).
		WithMetadataProfile(catalogac.MusicMetadataProfile()).
		WithQualityProfileRef(d.QualityProfileRef).
		WithRootFolderRef(root.Name).
		WithAddOptions(catalogac.ArtistAddOptions().
			WithMonitor(artistMonitor(d)).
			WithSearchForMissing(false))
	if d.MonitorNewItems != "" {
		spec = spec.WithMonitorNewItems(d.MonitorNewItems)
	}
	if folder != "" {
		spec = spec.WithFolder(folder)
	}
	if len(d.Tags) > 0 {
		spec = spec.WithTags(d.Tags...)
	}
	if _, err := k8s.Apply(ctx, a.Client, mediafilespec.FieldManager, catalogac.Artist(name, ns).WithSpec(spec)); err != nil {
		return fmt.Errorf("scanapply: create artist %s: %w", name, err)
	}
	return nil
}

// applyAuthor creates the Author a scan found by its folder (D16), as
// applyArtist does the Artist: the pinned folder, the root's defaults,
// its books monitored as the root is by default and no add-time search, and works listed in English
// alone (metadataProfile.allowedLanguages [en], as Add New's author). An
// Author's monitorNewItems is all or none: the root's "new", which only an
// artist has, leaves it to the CRD's default, all.
func (a *Applier) applyAuthor(ctx context.Context, ns, name, olid string, root *catalogv1alpha1.RootFolder, folder string) error {
	d := root.Spec.Defaults
	spec := catalogac.AuthorSpec().
		WithOpenLibraryID(olid).
		WithMonitored(monitoredByDefault(d)).
		WithMetadataProfile(catalogac.BookMetadataProfile().WithAllowedLanguages(scannedAuthorLanguage)).
		WithQualityProfileRef(d.QualityProfileRef).
		WithRootFolderRef(root.Name).
		WithAddOptions(catalogac.AuthorAddOptions().
			WithMonitor(authorMonitor(d)).
			WithSearchForMissing(false))
	switch mode := catalogv1alpha1.MonitorNewChildrenMode(d.MonitorNewItems); mode {
	case catalogv1alpha1.MonitorNewChildrenAll, catalogv1alpha1.MonitorNewChildrenNone:
		spec = spec.WithMonitorNewItems(mode)
	}
	if folder != "" {
		spec = spec.WithFolder(folder)
	}
	if len(d.Tags) > 0 {
		spec = spec.WithTags(d.Tags...)
	}
	if _, err := k8s.Apply(ctx, a.Client, mediafilespec.FieldManager, catalogac.Author(name, ns).WithSpec(spec)); err != nil {
		return fmt.Errorf("scanapply: create author %s: %w", name, err)
	}
	return nil
}

// artistMonitor and authorMonitor are a scanned container's add-time
// monitor mode under the root's defaults ([childrenMonitoredByDefault]).
func artistMonitor(d catalogv1alpha1.RootDefaults) catalogv1alpha1.ArtistMonitorMode {
	if childrenMonitoredByDefault(d) {
		return catalogv1alpha1.ArtistMonitorAll
	}
	return catalogv1alpha1.ArtistMonitorNone
}

func authorMonitor(d catalogv1alpha1.RootDefaults) catalogv1alpha1.AuthorMonitorMode {
	if childrenMonitoredByDefault(d) {
		return catalogv1alpha1.AuthorMonitorAll
	}
	return catalogv1alpha1.AuthorMonitorNone
}

// scannedAuthorLanguage is the one language a scanned author lists works in
// (spec.metadataProfile.allowedLanguages), Add New's own (ui/actions'
// addedAuthorLanguage).
const scannedAuthorLanguage = "en"

// applyAudiobook creates the Audiobook a scan found by its
// "<author>/<title>" folder (D16): pinned to that folder, in the Audible
// region the agent resolved its ASIN in (the root's defaults.region when
// the proposal names none; unset, the CRD's us), with the root's defaults
// and no add-time search, its files on disk already; linked to its Author
// (spec.authorRef) when exactly one Author of this root folder is named as
// the author folder is (audiobookAuthor), as Add New links one. No Author
// is created here: the Audiobook controller creates the one its metadata
// credits.
func (a *Applier) applyAudiobook(
	ctx context.Context, ns, name string, c *schema.ItemCreate, root *catalogv1alpha1.RootFolder, folder string,
) error {
	d := root.Spec.Defaults
	spec := catalogac.AudiobookSpec().
		WithASIN(c.ASIN).
		WithMonitored(monitoredByDefault(d)).
		WithQualityProfileRef(d.QualityProfileRef).
		WithRootFolderRef(root.Name).
		WithAddOptions(catalogac.AudiobookAddOptions().WithSearchForMissing(false))
	region := catalogv1alpha1.AudiobookRegion(c.Region)
	if region == "" {
		region = d.Region
	}
	if region != "" {
		spec = spec.WithRegion(region)
	}
	if folder != "" {
		spec = spec.WithFolder(folder)
	}
	if len(d.Tags) > 0 {
		spec = spec.WithTags(d.Tags...)
	}
	authorRef, err := a.audiobookAuthor(ctx, ns, root.Name, folder)
	if err != nil {
		return err
	}
	if authorRef != "" {
		spec = spec.WithAuthorRef(authorRef)
	}
	if _, err := k8s.Apply(ctx, a.Client, mediafilespec.FieldManager, catalogac.Audiobook(name, ns).WithSpec(spec)); err != nil {
		return fmt.Errorf("scanapply: create audiobook %s: %w", name, err)
	}
	return nil
}

// audiobookAuthor is the Author a scanned audiobook links to: the one
// Author of ns under the audiobook's own root folder whose metadata name is
// the author folder's (the first segment of "<author>/<title>"), compared
// through release.TitleNorm, as Add New compares (ui's authorsNamed). None
// -- no author folder, no Author of the name, two of it, an Author without
// metadata yet -- links none, never a guess: the Audiobook controller files
// it under the author its metadata credits once that lands
// (audiobook.CreditedAuthor), and the audiobook's Edit dialog links one by
// hand.
//
// An Author of another root folder is no candidate (2026-12-13): an
// audiobook's author is the artist of its own library, whose folder holds
// the audiobook and takes the artist.nfo and the photo, and an author of
// books under a book root has neither there. The same person is an Author
// of each library they are in.
func (a *Applier) audiobookAuthor(ctx context.Context, ns, rootFolder, folder string) (string, error) {
	author, _, ok := strings.Cut(folder, "/")
	if !ok {
		return "", nil
	}
	want := release.TitleNorm(author)
	if want == "" {
		return "", nil
	}
	var list catalogv1alpha1.AuthorList
	if err := a.reader().List(ctx, &list, client.InNamespace(ns)); err != nil {
		return "", fmt.Errorf("scanapply: list authors in %s: %w", ns, err)
	}
	var match []string
	for i := range list.Items {
		if list.Items[i].Spec.RootFolderRef != rootFolder {
			continue
		}
		if md := list.Items[i].Status.Metadata; md != nil && md.Name != "" && release.TitleNorm(md.Name) == want {
			match = append(match, list.Items[i].Name)
		}
	}
	if len(match) != 1 {
		logging.FromContext(ctx).Info("scanapply: no one Author of the audiobook's author folder; no author linked",
			"authorFolder", author, "authors", match)
		return "", nil
	}
	return match[0], nil
}

// applyAlbum creates the album a scanned music file's tags name when its
// artist's metadata profile does not list it (tagAlbum, owner 2026-11-16),
// under import-worker: named, owned and specified as the Artist fan-out
// creates an album (artist.ensureAlbum: its artist, its release group, the
// Artist its controller), and unmonitored, since it is there for the files
// on disk and never to be searched. The Album reconciler lists its tracks,
// and the next scan of the artist's folder attributes its files.
//
// It is a create, and an album that exists already is left as it is: a
// second find of it sends nothing, so a person who monitored it since
// keeps it monitored (the native-columns design, §3.2: this write only ever
// meant to create, and an apply that finds a live object is judged as a
// write to its fields).
func (a *Applier) applyAlbum(
	ctx context.Context, ns, name string, c *schema.ItemCreate, artist *catalogv1alpha1.Artist,
) error {
	al := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: ns,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: catalogv1alpha1.GroupVersion.String(), Kind: "Artist",
				Name: artist.Name, UID: artist.UID,
				Controller: new(true), BlockOwnerDeletion: new(true),
			}},
		},
		Spec: catalogv1alpha1.AlbumSpec{ArtistRef: artist.Name, ReleaseGroupID: c.ReleaseGroupID, Monitored: new(false)},
	}
	if err := a.Client.Create(ctx, al, client.FieldOwner(string(mediafilespec.FieldManager))); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("scanapply: create album %s: %w", name, err)
	}
	return nil
}

// applyMovie creates the Movie a scanned file names, under import-worker,
// as the rescan rendered it: addMethod "scan", and no search for it -- its
// file is already on disk.
func (a *Applier) applyMovie(ctx context.Context, ns, name string, tmdbID int64, profile, root string) error {
	ac := catalogac.Movie(name, ns).WithSpec(
		catalogac.MovieSpec().
			WithTmdbID(tmdbID).
			WithQualityProfileRef(profile).
			WithRootFolderRef(root).
			WithAddOptions(catalogac.MovieAddOptions().
				WithSearchForMovie(false).
				WithAddMethod(catalogv1alpha1.MovieAddMethodScan)),
	)
	if _, err := k8s.Apply(ctx, a.Client, mediafilespec.FieldManager, ac); err != nil {
		return fmt.Errorf("scanapply: create movie %s: %w", name, err)
	}
	return nil
}

// applySeries creates the series a scan found by its folder's TheTVDB id,
// under import-worker, as the rescan rendered it: pinned to that folder
// (spec.folder), monitoring every season but the specials (monitor
// unmonitorSpecials: a monitored series monitors all of its seasons, owner
// 2026-10-27; it monitored nothing until then), and no add-time search.
func (a *Applier) applySeries(ctx context.Context, ns, name string, tvdbID int64, profile, root, folder string) error {
	spec := catalogac.SeriesSpec().
		WithTvdbID(tvdbID).
		WithQualityProfileRef(profile).
		WithRootFolderRef(root).
		WithAddOptions(catalogac.SeriesAddOptions().
			WithMonitor(catalogv1alpha1.SeriesMonitorUnmonitorSpecials).
			WithSearchForMissing(false).
			WithSearchForCutoffUnmet(false))
	if folder != "" {
		spec = spec.WithFolder(folder)
	}
	if _, err := k8s.Apply(ctx, a.Client, mediafilespec.FieldManager, catalogac.Series(name, ns).WithSpec(spec)); err != nil {
		return fmt.Errorf("scanapply: create series %s: %w", name, err)
	}
	return nil
}

// excluded looks provider/id up in the clustarr-import-exclusions bucket,
// the lookup an import list makes. With no bus nothing is excluded.
func (a *Applier) excluded(ctx context.Context, provider, id string) (events.ExclusionEntry, bool, error) {
	if a.Bus == nil || id == "" {
		return events.ExclusionEntry{}, false, nil
	}
	entry, err := a.Bus.KV(events.BucketImportExclusions).Get(ctx, events.ExclusionKey(provider, id))
	switch {
	case errors.Is(err, events.ErrKeyNotFound):
		return events.ExclusionEntry{}, false, nil
	case err != nil:
		return events.ExclusionEntry{}, false, fmt.Errorf("scanapply: look up exclusion %s/%s: %w", provider, id, err)
	}
	decoded, err := events.DecodeExclusionEntry(entry.Value)
	return decoded, true, err
}

// validateManual validates a person's manual target again before anything
// is written (P45): it must hold files of the root folder's kind, exist,
// and be stored under this root folder. reason is why it no longer fits.
func (a *Applier) validateManual(
	ctx context.Context, ns string, root *catalogv1alpha1.RootFolder, ref commonv1.MediaRef,
) (reason string, err error) {
	if !importtarget.FileRefFitsRoot(ref, root.Spec.Kind) {
		return fmt.Sprintf("the manual target %s/%s cannot be assigned files under root folder %q, which is a %s root",
			ref.Kind, ref.Name, root.Name, root.Spec.Kind), nil
	}
	itemRoot, ok, err := itemRootFolder(ctx, a.reader(), ns, ref)
	switch {
	case err != nil:
		return "", err
	case !ok:
		return fmt.Sprintf("the manual target %s/%s no longer exists", ref.Kind, ref.Name), nil
	case itemRoot != root.Name:
		return fmt.Sprintf("the manual target %s/%s is stored under root folder %q, not %q",
			ref.Kind, ref.Name, itemRoot, root.Name), nil
	}
	return "", nil
}

// itemRootFolder reads the item ref names and whatever parent names its
// root folder: ok is false when any of them does not exist.
func itemRootFolder(ctx context.Context, r client.Reader, ns string, ref commonv1.MediaRef) (root string, ok bool, err error) {
	get := func(name string, obj client.Object) (bool, error) {
		switch err := r.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj); {
		case apierrors.IsNotFound(err):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("scanapply: get %s %s/%s: %w", ref.Kind, ns, name, err)
		}
		return true, nil
	}
	switch ref.Kind {
	case commonv1.MediaKindMovie:
		var m catalogv1alpha1.Movie
		ok, err := get(ref.Name, &m)
		return m.Spec.RootFolderRef, ok, err
	case commonv1.MediaKindSeries:
		var s catalogv1alpha1.Series
		ok, err := get(ref.Name, &s)
		return s.Spec.RootFolderRef, ok, err
	case commonv1.MediaKindEpisode:
		var ep catalogv1alpha1.Episode
		if ok, err := get(ref.Name, &ep); !ok || err != nil {
			return "", ok, err
		}
		var s catalogv1alpha1.Series
		ok, err := get(ep.Spec.SeriesRef, &s)
		return s.Spec.RootFolderRef, ok, err
	case commonv1.MediaKindAlbum:
		var al catalogv1alpha1.Album
		if ok, err := get(ref.Name, &al); !ok || err != nil {
			return "", ok, err
		}
		var ar catalogv1alpha1.Artist
		ok, err := get(al.Spec.ArtistRef, &ar)
		return ar.Spec.RootFolderRef, ok, err
	case commonv1.MediaKindBook:
		var b catalogv1alpha1.Book
		if ok, err := get(ref.Name, &b); !ok || err != nil {
			return "", ok, err
		}
		if r := ptr.Deref(b.Spec.RootFolderRef, ""); r != "" {
			return r, true, nil
		}
		if au := ptr.Deref(b.Spec.AuthorRef, ""); au != "" {
			var author catalogv1alpha1.Author
			ok, err := get(au, &author)
			return author.Spec.RootFolderRef, ok, err
		}
		return "", true, nil
	case commonv1.MediaKindAudiobook:
		var ab catalogv1alpha1.Audiobook
		ok, err := get(ref.Name, &ab)
		return ab.Spec.RootFolderRef, ok, err
	case commonv1.MediaKindIssue:
		var is catalogv1alpha1.Issue
		if ok, err := get(ref.Name, &is); !ok || err != nil {
			return "", ok, err
		}
		var co catalogv1alpha1.Comic
		ok, err := get(is.Spec.ComicRef, &co)
		return co.Spec.RootFolderRef, ok, err
	}
	return "", false, nil
}
