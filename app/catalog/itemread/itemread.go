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

// Package itemread is the manager's cache reads of a grab or search target
// (ADR-0019 §6.6, §7.3, §7.4): what the grab stage, the search stage and
// the Search controller each need to know about an item beside its own
// status -- its grab configuration (quality profile, delay profile, tags,
// its own or its container's), its current file as pkg/decision reads it,
// its grab owner and the entries covering it, whether it and its container
// are monitored, whether it is out, and the namespace's DownloadClients and
// Indexers. The three read one item through this one code, so the grab
// planner, the search planner and an interactive Search's results agree on
// what the item has (the rule app/catalog/worker/search's snapshot and the
// RSS matcher's resolve kept before the decisions moved).
//
// It reads through the reader it is given -- the manager's cache -- and
// writes nothing. The agents never link it.
package itemread

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/delay"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// Kind is an item object's Kind ("Movie", "Episode", …), "" for any other
// object.
func Kind(o client.Object) string {
	switch o.(type) {
	case *catalogv1alpha1.Movie:
		return "Movie"
	case *catalogv1alpha1.Episode:
		return "Episode"
	case *catalogv1alpha1.Series:
		return "Series"
	case *catalogv1alpha1.Album:
		return "Album"
	case *catalogv1alpha1.Book:
		return "Book"
	case *catalogv1alpha1.Audiobook:
		return "Audiobook"
	case *catalogv1alpha1.Issue:
		return "Issue"
	case *catalogv1alpha1.Comic:
		return "Comic"
	case *catalogv1alpha1.Artist:
		return "Artist"
	case *catalogv1alpha1.Author:
		return "Author"
	}
	return ""
}

// MediaKind is an item object's commonv1.MediaKind, "" for any other object.
func MediaKind(o client.Object) commonv1.MediaKind {
	return commonv1.MediaKind(strings.ToLower(Kind(o)))
}

// Ref is o's schema.ItemRef.
func Ref(o client.Object) schema.ItemRef {
	return schema.ItemRef{Kind: Kind(o), Ref: schema.Ref{Namespace: o.GetNamespace(), Name: o.GetName(), UID: string(o.GetUID())}}
}

// New is an empty object of an item Kind ("Movie", "movie"), false for any
// other kind.
func New(kind string) (client.Object, bool) {
	switch strings.ToLower(kind) {
	case "movie":
		return &catalogv1alpha1.Movie{}, true
	case "episode":
		return &catalogv1alpha1.Episode{}, true
	case "series":
		return &catalogv1alpha1.Series{}, true
	case "album":
		return &catalogv1alpha1.Album{}, true
	case "book":
		return &catalogv1alpha1.Book{}, true
	case "audiobook":
		return &catalogv1alpha1.Audiobook{}, true
	case "issue":
		return &catalogv1alpha1.Issue{}, true
	case "comic":
		return &catalogv1alpha1.Comic{}, true
	}
	return nil, false
}

// Config is the grab configuration governing an item: the QualityProfile it
// ranks under, and the DelayProfile ref and tags that select its delay.
type Config struct {
	QualityProfileRef string
	DelayProfileRef   *string
	Tags              []string
}

// ConfigOf reads item's Config: a Movie's, Series', Audiobook's or Comic's
// own; an Episode's Series'; an Issue's Comic's; an Album's own profile
// override, else its Artist's, with the Artist's delay ref and tags; a
// Book's likewise from its Author (a standalone Book has its own profile
// and no delay ref). A container that is gone leaves what it would have
// given empty.
func ConfigOf(ctx context.Context, r client.Reader, item client.Object) (Config, error) {
	ns := item.GetNamespace()
	switch t := item.(type) {
	case *catalogv1alpha1.Movie:
		return Config{QualityProfileRef: t.Spec.QualityProfileRef, DelayProfileRef: t.Spec.DelayProfileRef, Tags: t.Spec.Tags}, nil
	case *catalogv1alpha1.Series:
		return Config{QualityProfileRef: t.Spec.QualityProfileRef, DelayProfileRef: t.Spec.DelayProfileRef, Tags: t.Spec.Tags}, nil
	case *catalogv1alpha1.Episode:
		var s catalogv1alpha1.Series
		if err := get(ctx, r, ns, t.Spec.SeriesRef, &s); err != nil {
			return Config{}, err
		}
		return Config{QualityProfileRef: s.Spec.QualityProfileRef, DelayProfileRef: s.Spec.DelayProfileRef, Tags: s.Spec.Tags}, nil
	case *catalogv1alpha1.Audiobook:
		return Config{QualityProfileRef: t.Spec.QualityProfileRef, DelayProfileRef: t.Spec.DelayProfileRef, Tags: t.Spec.Tags}, nil
	case *catalogv1alpha1.Comic:
		return Config{QualityProfileRef: t.Spec.QualityProfileRef, DelayProfileRef: t.Spec.DelayProfileRef, Tags: t.Spec.Tags}, nil
	case *catalogv1alpha1.Issue:
		var co catalogv1alpha1.Comic
		if err := get(ctx, r, ns, t.Spec.ComicRef, &co); err != nil {
			return Config{}, err
		}
		return Config{QualityProfileRef: co.Spec.QualityProfileRef, DelayProfileRef: co.Spec.DelayProfileRef, Tags: co.Spec.Tags}, nil
	case *catalogv1alpha1.Album:
		var artist catalogv1alpha1.Artist
		if err := get(ctx, r, ns, t.Spec.ArtistRef, &artist); err != nil {
			return Config{}, err
		}
		return Config{
			QualityProfileRef: ptr.Deref(t.Spec.QualityProfileRef, artist.Spec.QualityProfileRef),
			DelayProfileRef:   artist.Spec.DelayProfileRef, Tags: artist.Spec.Tags,
		}, nil
	case *catalogv1alpha1.Book:
		cfg := Config{QualityProfileRef: ptr.Deref(t.Spec.QualityProfileRef, "")}
		name := ptr.Deref(t.Spec.AuthorRef, "")
		if name == "" {
			return cfg, nil
		}
		var author catalogv1alpha1.Author
		if err := get(ctx, r, ns, name, &author); err != nil {
			return Config{}, err
		}
		if cfg.QualityProfileRef == "" {
			cfg.QualityProfileRef = author.Spec.QualityProfileRef
		}
		cfg.DelayProfileRef, cfg.Tags = author.Spec.DelayProfileRef, author.Spec.Tags
		return cfg, nil
	}
	return Config{}, fmt.Errorf("itemread: %T is not an item", item)
}

// get reads ns/name into o; a missing object (or an empty name) leaves o
// empty and is no error, since what it would have given is simply unset.
func get(ctx context.Context, r client.Reader, ns, name string, o client.Object) error {
	if name == "" {
		return nil
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, o); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("itemread: get %T %s/%s: %w", o, ns, name, err)
	}
	return nil
}

// ErrNoProfile is Profile's answer for an item with no profile ref, or one
// naming a QualityProfile that does not exist or does not resolve.
var ErrNoProfile = errors.New("itemread: no usable quality profile")

// Profile resolves the cluster-scoped QualityProfile name against the loaded
// TRaSH catalogue.
func Profile(ctx context.Context, r client.Reader, name string) (*quality.Profile, error) {
	if name == "" {
		return nil, fmt.Errorf("%w: the item names none", ErrNoProfile)
	}
	var qp catalogv1alpha1.QualityProfile
	if err := r.Get(ctx, client.ObjectKey{Name: name}, &qp); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: QualityProfile %q not found", ErrNoProfile, name)
		}
		return nil, fmt.Errorf("itemread: get QualityProfile %q: %w", name, err)
	}
	p, errs := quality.FromCRD(&qp, catalogue.LoadedCatalogue())
	if len(errs) > 0 {
		return nil, fmt.Errorf("%w: QualityProfile %q: %w", ErrNoProfile, name, errs[0])
	}
	return &p, nil
}

// ItemProfile is Profile(name) as item's audio policy: decision.ForDub with
// its DubState, so an anime whose MAL id the MAL-Dubs list does not name
// wants no English, and one whose dub is still airing wants it optionally.
func ItemProfile(ctx context.Context, r client.Reader, item client.Object, name string) (*quality.Profile, error) {
	p, err := Profile(ctx, r, name)
	if err != nil {
		return nil, err
	}
	*p = decision.ForDub(*p, DubState(ctx, r, item))
	return p, nil
}

// DubState is item's English dub as the MAL-Dubs list ctx carries knows it
// (pkg/dubs): a Movie's and a Series' their own, an Episode's its Series';
// Ungoverned for anything else, or with no list.
func DubState(ctx context.Context, r client.Reader, item client.Object) dubs.State {
	ix := dubs.From(ctx)
	if ix == nil {
		return dubs.Ungoverned
	}
	switch t := item.(type) {
	case *catalogv1alpha1.Movie:
		return ix.Movie(t)
	case *catalogv1alpha1.Series:
		return ix.Series(t)
	case *catalogv1alpha1.Episode:
		var s catalogv1alpha1.Series
		if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Spec.SeriesRef}, &s); err == nil {
			return ix.Series(&s)
		}
	}
	return dubs.Ungoverned
}

// Delay is the DelayProfile spec governing cfg in ns (spec §8.2's order,
// app/catalog/delay.Resolve): the zero spec -- no delay -- when no profile
// matches, as an operator who removed the chart's catch-all meant.
func Delay(ctx context.Context, r client.Reader, ns string, cfg Config) (catalogv1alpha1.DelayProfileSpec, error) {
	var list catalogv1alpha1.DelayProfileList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return catalogv1alpha1.DelayProfileSpec{}, fmt.Errorf("itemread: list DelayProfiles: %w", err)
	}
	dp, err := delay.Resolve(cfg.DelayProfileRef, cfg.Tags, list.Items)
	if err != nil {
		return catalogv1alpha1.DelayProfileSpec{}, nil
	}
	return dp.Spec, nil
}

// CurrentOf is mf as pkg/decision's Current: quality, revision, format score
// and matched formats from the spec frozen at import (spec §8.4), the
// transcoded verdict (rollup.Transcoded, the one place the rule lives), the
// probed audio languages, video codec and HDR format, and the source title
// and info hash frozen at import (ADR-0019 §6.2).
func CurrentOf(mf *catalogv1alpha1.MediaFile) *decision.Current {
	if mf == nil {
		return nil
	}
	cur := &decision.Current{
		Quality:        mf.Spec.Quality,
		Revision:       mf.Spec.Revision,
		FormatScore:    int(mf.Spec.FormatScore),
		Formats:        mf.Spec.MatchedFormats,
		Transcoded:     rollup.Transcoded(mf),
		AudioLanguages: rollup.ProbedAudioLanguages(mf),
		BytesPerSecond: mf.BytesPerSecond(),
		Undecodable:    rollup.UndecodableVideo(mf) != "",
	}
	// An upgradeable transcode's codec and HDR are the transcode's, no
	// baseline of the release it is read as.
	if mi := mf.Status.MediaInfo; mi != nil && !mf.Upgradeable() {
		cur.VideoCodec, cur.HDR = mi.VideoCodec, mi.Hdr
	}
	if from := mf.Spec.ImportedFrom; from != nil {
		cur.SourceTitle = from.ReleaseTitle
		cur.SourceHash = from.InfoHash
	}
	return cur
}

// Current reads the file item already has as pkg/decision's Current, nil for
// none: a Movie's, Episode's, Book's or Issue's one MediaFile (fileRef); an
// Album's or Audiobook's status.quality rollup, since each is several
// MediaFiles and the rollup is what an upgrade has to beat. A fileRef whose
// MediaFile is gone reads as no file (the rollup has not caught up with a
// deletion; deciding as if there were no file can only approve an upgrade).
func Current(ctx context.Context, r client.Reader, item client.Object) (*decision.Current, error) {
	var (
		hasFile bool
		ref     *string
	)
	switch t := item.(type) {
	case *catalogv1alpha1.Movie:
		hasFile, ref = t.Status.HasFile, t.Status.FileRef
	case *catalogv1alpha1.Episode:
		hasFile, ref = t.Status.HasFile, t.Status.FileRef
	case *catalogv1alpha1.Book:
		hasFile, ref = t.Status.HasFile, t.Status.FileRef
	case *catalogv1alpha1.Issue:
		hasFile, ref = t.Status.HasFile, t.Status.FileRef
	case *catalogv1alpha1.Album:
		// An album with a track of its selected release missing is
		// decided as having no file (Lidarr's UpgradeDiskSpecification
		// skips the upgrade check while TracksWithoutFiles holds): it is
		// below its cutoff for the track, not for its files' quality, and
		// against its lowest file a release of the same quality was "not
		// an upgrade", so the search the TracksMissing reason asks for
		// could approve nothing that fills the track. The import still
		// judges each track it would replace (importplan's per-track gate).
		// An album whose files are tied to no track (imported before
		// design D6, not rescanned since) keeps its files' quality: the
		// import cannot tell which of its tracks such a file is, so it
		// holds a release for a person, and searching again would only
		// grab one more.
		missing := t.Status.CutoffReason == commonv1.CutoffReasonTracksMissing && t.Status.TrackFileCount > 0
		if t.Status.FileQuality != nil && !missing {
			return &decision.Current{Quality: *t.Status.FileQuality, FormatScore: int(t.Status.FileFormatScore)}, nil
		}
		return nil, nil
	case *catalogv1alpha1.Audiobook:
		if t.Status.HasFile && t.Status.FileQuality != nil {
			return &decision.Current{Quality: *t.Status.FileQuality}, nil
		}
		return nil, nil
	default:
		return nil, nil
	}
	if !hasFile || ref == nil || *ref == "" {
		return nil, nil
	}
	var mf catalogv1alpha1.MediaFile
	if err := r.Get(ctx, client.ObjectKey{Namespace: item.GetNamespace(), Name: *ref}, &mf); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("itemread: get MediaFile %s: %w", *ref, err)
	}
	cur := CurrentOf(&mf)
	// A file cut short in its download is judged against its item's
	// listed runtime (MediaFile.CutShort), which the file does not carry.
	if cur != nil {
		switch t := item.(type) {
		case *catalogv1alpha1.Movie:
			if t.Status.Metadata != nil {
				cur.Truncated = rollup.CutShort(&mf, t.Status.Metadata.RuntimeMinutes) > 0
			}
		case *catalogv1alpha1.Episode:
			cur.Truncated = rollup.CutShort(&mf, t.Status.RuntimeMinutes) > 0
		}
	}
	// An episode's file of the wrong shape is its reconciler's verdict
	// (status.cutoffReason), which read the series' setting.
	if ep, ok := item.(*catalogv1alpha1.Episode); ok && cur != nil && ep.Status.CutoffReason == rollup.ReasonWrongAspectRatio {
		cur.WrongAspect = true
	}
	return cur, nil
}

// Owner is item's grab owner (ADR-0019 §6.1): an Episode's Series, an
// Issue's Comic, every other item itself. nil when the container is gone.
func Owner(ctx context.Context, r client.Reader, item client.Object) (client.Object, error) {
	ns := item.GetNamespace()
	var (
		name string
		o    client.Object
	)
	switch t := item.(type) {
	case *catalogv1alpha1.Episode:
		name, o = t.Spec.SeriesRef, &catalogv1alpha1.Series{}
	case *catalogv1alpha1.Issue:
		name, o = t.Spec.ComicRef, &catalogv1alpha1.Comic{}
	default:
		return item, nil
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, o); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("itemread: get the owner of %s: %w", item.GetName(), err)
	}
	return o, nil
}

// Covers reports whether entry e on item's owner covers item: an Episode's
// season and number, an Issue's number, every other item always (its owner
// is itself).
func Covers(e *catalogv1alpha1.DownloadEntry, item client.Object) bool {
	switch t := item.(type) {
	case *catalogv1alpha1.Episode:
		return rollup.CoversEpisode(e, t.Name, t.Spec.SeasonNumber, t.Spec.EpisodeNumber)
	case *catalogv1alpha1.Issue:
		return rollup.CoversIssue(e, t.Name, t.Spec.Number)
	}
	return true
}

// OwnMonitored is item's own spec.monitored (default true), its container's
// left out. The three non-video containers (Artist, Author, Comic) read
// theirs too, since their children's Monitored consults them.
func OwnMonitored(item client.Object) bool {
	switch t := item.(type) {
	case *catalogv1alpha1.Movie:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Series:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Comic:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Artist:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Author:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Album:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Book:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Audiobook:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Episode:
		return ptr.Deref(t.Spec.Monitored, true)
	case *catalogv1alpha1.Issue:
		return ptr.Deref(t.Spec.Monitored, true)
	}
	return false
}

// Monitored reports item monitored, and its container monitored too: an
// Episode's Series, an Issue's Comic (Sonarr's
// MonitoredEpisodeSpecification, P2), and since 2026-11-10 (design D3,
// Lidarr's and Readarr's semantics, which the RSS matcher already applied)
// an Album's Artist and a Book's Author -- a standalone Book has none and
// reads its own flag alone. A container that is gone reads as unmonitored,
// but for an Audiobook's Author, which is a link and no owner.
func Monitored(ctx context.Context, r client.Reader, item client.Object) (bool, error) {
	if !OwnMonitored(item) {
		return false, nil
	}
	ns := item.GetNamespace()
	var (
		name      string
		container client.Object
	)
	switch t := item.(type) {
	case *catalogv1alpha1.Episode:
		name, container = t.Spec.SeriesRef, &catalogv1alpha1.Series{}
	case *catalogv1alpha1.Issue:
		name, container = t.Spec.ComicRef, &catalogv1alpha1.Comic{}
	case *catalogv1alpha1.Album:
		name, container = t.Spec.ArtistRef, &catalogv1alpha1.Artist{}
	case *catalogv1alpha1.Book:
		if t.Spec.AuthorRef == nil || *t.Spec.AuthorRef == "" {
			return true, nil
		}
		name, container = *t.Spec.AuthorRef, &catalogv1alpha1.Author{}
	case *catalogv1alpha1.Audiobook:
		// An Audiobook under an Author (spec.authorRef, design D11) is
		// gated by it as a Book is; one naming none is its own, and so
		// is one whose Author is gone: an Author does not own its
		// Audiobooks as it owns its Books, so deleting one leaves them
		// in the library, and they are not held back for good by the
		// name of an Author that is no longer there (2026-12-13).
		if t.Spec.AuthorRef == nil || *t.Spec.AuthorRef == "" {
			return true, nil
		}
		var author catalogv1alpha1.Author
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: *t.Spec.AuthorRef}, &author); err != nil {
			return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
		}
		return OwnMonitored(&author), nil
	default:
		return true, nil
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, container); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return OwnMonitored(container), nil
}

// Available is §8.2's availability input: a Movie's status.available; an
// Episode's air date, else its phase (a blank phase with no air date is not
// available, so an unaired episode's fakes are never grabbed); an Album's,
// Book's or Audiobook's release date and an Issue's cover date, an unknown
// date counting as out (Lidarr, Readarr and Mylar decide undated ones).
func Available(item client.Object, now time.Time) bool {
	switch t := item.(type) {
	case *catalogv1alpha1.Movie:
		return t.Status.Available
	case *catalogv1alpha1.Episode:
		if t.Status.AirDate != nil {
			return !t.Status.AirDate.After(now)
		}
		return t.Status.Phase != "" && t.Status.Phase != catalogv1alpha1.EpisodePhaseUnaired
	case *catalogv1alpha1.Album:
		return t.Status.Metadata == nil || releasedBy(t.Status.Metadata.ReleaseDate, now)
	case *catalogv1alpha1.Book:
		return t.Status.Metadata == nil || releasedBy(t.Status.Metadata.ReleaseDate, now)
	case *catalogv1alpha1.Audiobook:
		return t.Status.Metadata == nil || releasedBy(t.Status.Metadata.ReleaseDate, now)
	case *catalogv1alpha1.Issue:
		return releasedBy(t.Status.Date, now)
	}
	return true
}

func releasedBy(d *metav1.Time, now time.Time) bool { return d == nil || !d.After(now) }

// ReleaseIn is how long until an Album, Book or Audiobook is released --
// when Available turns true with nothing else moving -- zero when it is
// already, has no date, or is another kind. The kind names it as a due time,
// as an Episode names its air date (the stranded-due audit's I2,
// 2026-12-01: a leaf read Unavailable past its release until something
// else woke it, so a new release went unsearched).
func ReleaseIn(item client.Object, now time.Time) time.Duration {
	var d *metav1.Time
	switch t := item.(type) {
	case *catalogv1alpha1.Album:
		if t.Status.Metadata != nil {
			d = t.Status.Metadata.ReleaseDate
		}
	case *catalogv1alpha1.Book:
		if t.Status.Metadata != nil {
			d = t.Status.Metadata.ReleaseDate
		}
	case *catalogv1alpha1.Audiobook:
		if t.Status.Metadata != nil {
			d = t.Status.Metadata.ReleaseDate
		}
	}
	if d == nil || !d.After(now) {
		return 0
	}
	return d.Sub(now)
}

// OriginalLanguage is item's original language tag, BCP-47 verbatim: a
// Movie's metadata, an Episode's or Series' Series metadata; "" otherwise.
func OriginalLanguage(ctx context.Context, r client.Reader, item client.Object) string {
	switch t := item.(type) {
	case *catalogv1alpha1.Movie:
		if t.Status.Metadata != nil {
			return t.Status.Metadata.OriginalLanguage
		}
	case *catalogv1alpha1.Series:
		if t.Status.Metadata != nil {
			return t.Status.Metadata.OriginalLanguage
		}
	case *catalogv1alpha1.Episode:
		// Read, never written: no copy of the series' status (its metadata
		// and image set were most of what the file pass allocated).
		var s catalogv1alpha1.Series
		if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Spec.SeriesRef}, &s, client.UnsafeDisableDeepCopy); err == nil && s.Status.Metadata != nil {
			return s.Status.Metadata.OriginalLanguage
		}
	}
	return ""
}

// CropTarget is the display aspect ratio, in thousandths, mf's picture is
// cropped to in its transcode: its Episode's Series keeps another shape
// than the file's and crops (Series.CropTarget, spec.aspectRatioFix crop);
// 0 for a movie, a series that replaces, a file of the wanted shape and
// one whose shape no probe has read.
func CropTarget(ctx context.Context, r client.Reader, item client.Object, mf *catalogv1alpha1.MediaFile) int32 {
	ep, ok := item.(*catalogv1alpha1.Episode)
	if !ok || mf == nil || mf.Status.MediaInfo == nil {
		return 0
	}
	var s catalogv1alpha1.Series
	if err := r.Get(ctx, client.ObjectKey{Namespace: ep.Namespace, Name: ep.Spec.SeriesRef}, &s, client.UnsafeDisableDeepCopy); err != nil {
		return 0
	}
	return s.CropTarget(ep.Spec.SeasonNumber, mf.Status.MediaInfo.DisplayAspectMilli)
}

// TranscodeExcluded reports whether item, or an Episode's Series, carries
// transcode.clustarr.io/exclude: "true" (catalogv1alpha1.AnnotationTranscodeExclude).
func TranscodeExcluded(ctx context.Context, r client.Reader, item client.Object) bool {
	if item.GetAnnotations()[catalogv1alpha1.AnnotationTranscodeExclude] == "true" {
		return true
	}
	if e, ok := item.(*catalogv1alpha1.Episode); ok {
		var s catalogv1alpha1.Series
		if err := r.Get(ctx, client.ObjectKey{Namespace: e.Namespace, Name: e.Spec.SeriesRef}, &s, client.UnsafeDisableDeepCopy); err == nil {
			return s.Annotations[catalogv1alpha1.AnnotationTranscodeExclude] == "true"
		}
	}
	return false
}

// Protocols is the protocols of ns's enabled DownloadClients (P7).
func Protocols(ctx context.Context, r client.Reader, ns string) (map[commonv1.Protocol]bool, error) {
	var list downloadv1alpha1.DownloadClientList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("itemread: list DownloadClients: %w", err)
	}
	out := map[commonv1.Protocol]bool{}
	for i := range list.Items {
		if c := &list.Items[i]; ptr.Deref(c.Spec.Enabled, true) {
			out[c.Spec.Protocol] = true
		}
	}
	return out, nil
}

// Indexers lists ns's Indexers.
func Indexers(ctx context.Context, r client.Reader, ns string) ([]indexv1alpha1.Indexer, error) {
	var list indexv1alpha1.IndexerList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("itemread: list Indexers: %w", err)
	}
	return list.Items, nil
}

// Priorities maps each Indexer's name to its spec.priority (P9: the search
// agent ranks by it).
func Priorities(idxs []indexv1alpha1.Indexer) map[string]int32 {
	out := make(map[string]int32, len(idxs))
	for i := range idxs {
		out[idxs[i].Name] = idxs[i].Spec.Priority
	}
	return out
}

// Queue is pkg/decision's queue for item: the live entries on its owner
// covering it, of purpose (an audio donor is no video candidate, so an
// upgrade never waits on a dub, nor a dub on an upgrade); a pack among them
// holds it (decision.ReasonPackDownloading).
func Queue(entries []catalogv1alpha1.DownloadEntry, item client.Object, purpose commonv1.DownloadPurpose) []decision.Queued {
	var out []decision.Queued
	for i := range entries {
		e := &entries[i]
		if !rollup.EntryNonTerminal(e) || e.Purpose != purpose || !Covers(e, item) {
			continue
		}
		out = append(out, decision.Queued{
			Candidate: quality.Candidate{Quality: e.Release.Quality, Revision: e.Release.Revision, FormatScore: int(e.Release.FormatScore)},
			// A pack by its release, though it was taken for one episode
			// (grabplan's entryPack).
			Pack:      e.Pack() || (len(e.Episodes) == 1 && decision.PackTitle(e.Release.Title)),
			Languages: e.Release.Languages,
		})
	}
	return out
}

// Tombstoned reports whether a Blocklisted entry on the owner blocks rel
// for item: the same info hash, or the same indexer and GUID (ADR-0019
// §6.14, "no regrab in the gap").
func Tombstoned(entries []catalogv1alpha1.DownloadEntry, item client.Object, rel commonv1.ReleaseInfo) bool {
	for i := range entries {
		e := &entries[i]
		if e.Phase != commonv1.DownloadPhaseBlocklisted || !Covers(e, item) {
			continue
		}
		if rel.InfoHash != "" && strings.EqualFold(e.Release.InfoHash, rel.InfoHash) {
			return true
		}
		if rel.GUID != "" && e.Release.GUID == rel.GUID && e.Release.IndexerRef == rel.IndexerRef {
			return true
		}
	}
	return false
}

// HasFile is an item's status.hasFile: Movie, Episode, Book, Audiobook,
// Issue, and an Album with any track file (design D6: its hasFile is true
// while at least one track has one); false for any other.
func HasFile(o client.Object) bool {
	switch t := o.(type) {
	case *catalogv1alpha1.Movie:
		return t.Status.HasFile
	case *catalogv1alpha1.Album:
		return t.Status.HasFile
	case *catalogv1alpha1.Episode:
		return t.Status.HasFile
	case *catalogv1alpha1.Book:
		return t.Status.HasFile
	case *catalogv1alpha1.Audiobook:
		return t.Status.HasFile
	case *catalogv1alpha1.Issue:
		return t.Status.HasFile
	}
	return false
}

// The item indexes the remediation loop registers (app/remediation
// .RegisterIndexes), so a reader selects the few items a state names
// instead of decoding a whole kind (2026-11-03: the ledger rebuilds and the
// MAL-Dubs source listed every Movie, Episode and Series at the manager's
// start); for a library kind the store answers them from its index tables
// (the ADR-0025 batch, E4/E5).
const (
	// SearchInFlightIndex marks a searchable item whose status.searchDispatch
	// is in flight, with IndexTrue.
	SearchInFlightIndex = "remediation.item.searchInFlight"
	// SeasonSearchInFlightIndex marks a Series whose status.seasonSearch
	// dispatch, or a Comic whose status.volumeSearch dispatch, is in flight,
	// with IndexTrue.
	SeasonSearchInFlightIndex = "remediation.series.seasonSearchInFlight"
	// MetadataAskedIndex marks an item whose ask for its metadata document
	// is on record (status.metadataDispatch), with IndexTrue.
	MetadataAskedIndex = "remediation.item.metadataAsked"
	// AnimeIndex marks an anime Series or Movie with IndexTrue.
	AnimeIndex = "remediation.item.anime"
	// MALIndex is an anime Series' or Movie's MAL id.
	MALIndex = "remediation.item.mal"
	// BacklogIndex is a searchable item's backlog queue (BacklogValues):
	// the reason it is wanted, missing or cutoffUnmet, once it was searched
	// before. The BacklogSearch controller lists a namespace's backlog by
	// it.
	BacklogIndex = "remediation.item.backlog"
	// BacklogOldestIndex is BacklogIndex with the item's last live search:
	// "<reason>/<status.lastLiveSearchAt, RFC 3339 UTC, whole seconds>",
	// the zero time for none, so its values read in byte order are the
	// oldest first -- a BacklogSearch cycle reads only its picks by it
	// (Store.IndexFirst; the ADR-0025 batch, A1-20).
	BacklogOldestIndex = "remediation.item.backlogOldest"
	// ReplaceableIndex is an Episode's series while the Episode holds a
	// file a whole release replaces (ReplaceableValues). A Series' search
	// pass asks it whether a season of such files could be due a pack
	// query, without listing every Episode of the Series.
	ReplaceableIndex = "remediation.episode.replaceable"
	// IndexTrue is the one value of a marker index.
	IndexTrue = "true"
)

// Replaceable reports an Episode holding a file a whole release replaces:
// below its cutoff because no GPU here decodes its video, it lacks a
// wanted audio language, or it ends before its own chapters do
// (rollup.ReasonUndecodableVideo, ReasonMissingAudio, ReasonTruncated).
// Whether its search is due is the caller's (the search stage's
// replacesAsPack).
func Replaceable(ep *catalogv1alpha1.Episode) bool {
	if ep.Status.CutoffMet {
		return false
	}
	switch ep.Status.CutoffReason {
	case rollup.ReasonUndecodableVideo, rollup.ReasonMissingAudio, rollup.ReasonTruncated:
		return true
	}
	return false
}

// ReplaceableValues is ReplaceableIndex's extractor: a Replaceable
// Episode's seriesRef, nothing else.
func ReplaceableValues(o client.Object) []string {
	if ep, ok := o.(*catalogv1alpha1.Episode); ok && Replaceable(ep) && ep.Spec.SeriesRef != "" {
		return []string{ep.Spec.SeriesRef}
	}
	return nil
}

// SearchInFlightValues is SearchInFlightIndex's extractor.
func SearchInFlightValues(o client.Object) []string {
	if d := SearchDispatch(o); d != nil && d.InFlight() {
		return []string{IndexTrue}
	}
	return nil
}

// backlogHorizon is the instant BacklogValues judges against: an Issue is
// wanted from its cover date on (wantedcron's issueCandidate), and an
// index value cannot move with the clock, so the index takes every wanted
// issue and a cycle judges its date.
var backlogHorizon = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// BacklogValues is BacklogIndex's extractor: the item's wanted reason
// (wantedcron.CandidateOf) once it has been searched (an attempt or a
// lastSearchedAt), nothing else.
func BacklogValues(o client.Object) []string {
	c, ok := wantedcron.CandidateOf(o, backlogHorizon)
	if !ok || c.Reason == "" || (c.Attempts.Count == 0 && c.Attempts.Latest == nil) {
		return nil
	}
	return []string{string(c.Reason)}
}

// BacklogOldestValues is BacklogOldestIndex's extractor: BacklogValues'
// reason and the item's last live search, fixed width.
func BacklogOldestValues(o client.Object) []string {
	reasons := BacklogValues(o)
	if len(reasons) == 0 {
		return nil
	}
	at := time.Time{}
	if t := LastLiveSearchAt(o); t != nil {
		at = t.Time
	}
	return []string{reasons[0] + "/" + at.UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z")}
}

// LastSearchedAt is a searchable item's status.lastSearchedAt: when its
// last search that asked an indexer or the release index was answered.
func LastSearchedAt(o client.Object) *metav1.Time {
	switch t := o.(type) {
	case *catalogv1alpha1.Movie:
		return t.Status.LastSearchedAt
	case *catalogv1alpha1.Episode:
		return t.Status.LastSearchedAt
	case *catalogv1alpha1.Album:
		return t.Status.LastSearchedAt
	case *catalogv1alpha1.Book:
		return t.Status.LastSearchedAt
	case *catalogv1alpha1.Audiobook:
		return t.Status.LastSearchedAt
	case *catalogv1alpha1.Issue:
		return t.Status.LastSearchedAt
	}
	return nil
}

// SearchCounted reports a search dispatch that was answered as a search:
// closed, and lastSearched not before it. A dispatch every indexer was
// paced for, one with no indexer to ask and one nobody answered close
// without moving lastSearchedAt (searchplan.Decide), and are no search of
// the item: a redownload they were made for is still owed.
func SearchCounted(d *catalogv1alpha1.Dispatch, lastSearched *metav1.Time) bool {
	return d != nil && !d.InFlight() && lastSearched != nil && !lastSearched.Time.Before(d.DispatchedAt.Time)
}

// LastLiveSearchAt is a searchable item's status.lastLiveSearchAt.
func LastLiveSearchAt(o client.Object) *metav1.Time {
	switch t := o.(type) {
	case *catalogv1alpha1.Movie:
		return t.Status.LastLiveSearchAt
	case *catalogv1alpha1.Episode:
		return t.Status.LastLiveSearchAt
	case *catalogv1alpha1.Album:
		return t.Status.LastLiveSearchAt
	case *catalogv1alpha1.Book:
		return t.Status.LastLiveSearchAt
	case *catalogv1alpha1.Audiobook:
		return t.Status.LastLiveSearchAt
	case *catalogv1alpha1.Issue:
		return t.Status.LastLiveSearchAt
	}
	return nil
}

// SeasonSearchInFlightValues is SeasonSearchInFlightIndex's extractor: a
// Series' seasonSearch dispatch in flight, or a Comic's volumeSearch
// (ContainerSearch).
func SeasonSearchInFlightValues(o client.Object) []string {
	st := ContainerSearch(o)
	if st == nil || !st.Dispatch.InFlight() {
		return nil
	}
	return []string{IndexTrue}
}

// ContainerSearch is a container's pack-first search state: a Series'
// status.seasonSearch, a Comic's status.volumeSearch (2026-11-10 design
// D10: the Series' season machinery with the season layer removed, the one
// season being the volume); nil for any other object.
func ContainerSearch(o client.Object) *catalogv1alpha1.SeasonSearchState {
	switch t := o.(type) {
	case *catalogv1alpha1.Series:
		return t.Status.SeasonSearch
	case *catalogv1alpha1.Comic:
		return t.Status.VolumeSearch
	}
	return nil
}

// AnimeValues is AnimeIndex's extractor.
func AnimeValues(o client.Object) []string {
	if Anime(o) {
		return []string{IndexTrue}
	}
	return nil
}

// MALValues is MALIndex's extractor: an anime's MAL id.
func MALValues(o client.Object) []string {
	if !Anime(o) {
		return nil
	}
	if id := MALID(o); id != "" {
		return []string{id}
	}
	return nil
}

// Anime reports an anime Series (spec.seriesType) or Movie (its
// classification).
func Anime(o client.Object) bool {
	switch t := o.(type) {
	case *catalogv1alpha1.Series:
		return t.Spec.SeriesType == catalogv1alpha1.SeriesTypeAnime
	case *catalogv1alpha1.Movie:
		return t.Status.Classification != nil && t.Status.Classification.Anime
	}
	return false
}

// MALID is a Series' or Movie's MAL id from status.metadata.externalIDs,
// "" when it has none.
func MALID(o client.Object) string {
	switch t := o.(type) {
	case *catalogv1alpha1.Series:
		if t.Status.Metadata != nil {
			return t.Status.Metadata.ExternalIDs["mal"]
		}
	case *catalogv1alpha1.Movie:
		if t.Status.Metadata != nil {
			return t.Status.Metadata.ExternalIDs["mal"]
		}
	}
	return ""
}

// SearchDispatch is a searchable item's status.searchDispatch (ruling R12:
// Movie, Episode, Album, Book, Audiobook, Issue), nil for any other.
func SearchDispatch(o client.Object) *catalogv1alpha1.Dispatch {
	switch t := o.(type) {
	case *catalogv1alpha1.Movie:
		return t.Status.SearchDispatch
	case *catalogv1alpha1.Episode:
		return t.Status.SearchDispatch
	case *catalogv1alpha1.Album:
		return t.Status.SearchDispatch
	case *catalogv1alpha1.Book:
		return t.Status.SearchDispatch
	case *catalogv1alpha1.Audiobook:
		return t.Status.SearchDispatch
	case *catalogv1alpha1.Issue:
		return t.Status.SearchDispatch
	}
	return nil
}

// MetadataDispatch is o's ask for its metadata document as status records
// it, nil for none or a kind with no document of its own.
func MetadataDispatch(o client.Object) *catalogv1alpha1.MetadataDispatch {
	switch t := o.(type) {
	case *catalogv1alpha1.Movie:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Series:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Album:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Artist:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Author:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Book:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Audiobook:
		return t.Status.MetadataDispatch
	case *catalogv1alpha1.Comic:
		return t.Status.MetadataDispatch
	}
	return nil
}

// MetadataAskedValues is MetadataAskedIndex's extractor.
func MetadataAskedValues(o client.Object) []string {
	if MetadataDispatch(o) != nil {
		return []string{IndexTrue}
	}
	return nil
}

// Searchable reports a kind the search planner dispatches for (R12, P1): a
// Series or a Comic is never searched itself, its Episodes and Issues are.
func Searchable(kind string) bool {
	switch strings.ToLower(kind) {
	case "movie", "episode", "album", "book", "audiobook", "issue":
		return true
	}
	return false
}

// HasDonorAttempts reports a kind with status.donorSearchAttempts (Movie,
// Episode): the kinds an audio donor is searched for.
func HasDonorAttempts(kind string) bool {
	switch strings.ToLower(kind) {
	case "movie", "episode":
		return true
	}
	return false
}

// MovieIdentity is the decision.Identity of one Movie: every title it is
// known by, its year, and its tmdb and imdb ids.
//
// Search, the RSS matcher (search.MovieIdentity) and import's runtime rule
// all read it, so they agree on what the item IS. The tmdb id comes from
// spec, not metadata, so a movie whose metadata has not landed is still
// identifiable by id.
func MovieIdentity(m *catalogv1alpha1.Movie) decision.Identity {
	id := decision.Identity{IDs: map[string]string{}}
	if m.Spec.TmdbID != 0 {
		id.IDs[commonv1.IDKeyTMDB] = strconv.FormatInt(m.Spec.TmdbID, 10)
	}
	md := m.Status.Metadata
	if md == nil {
		return id
	}
	id.Titles = appendUniqueTitles(id.Titles, md.Title, md.OriginalTitle)
	id.Titles = appendUniqueTitles(id.Titles, md.AlternateTitles...)
	id.Year = int(md.Year)
	// Radarr's own rule is "Year or SecondaryYear" (ruling R-7): a release
	// named by the festival year of a film dated by its general release is
	// the same film, however far apart the two sit.
	id.SecondaryYear = int(md.SecondaryYear)
	if v := md.ExternalIDs[commonv1.IDKeyIMDB]; v != "" {
		id.IDs[commonv1.IDKeyIMDB] = v
	}
	return id
}

// appendUniqueTitles is dst plus each non-empty title it does not hold.
func appendUniqueTitles(dst []string, titles ...string) []string {
	for _, t := range titles {
		if t != "" && !slices.Contains(dst, t) {
			dst = append(dst, t)
		}
	}
	return dst
}
