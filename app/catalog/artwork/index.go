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

package artwork

import (
	"strconv"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/objindex"
)

// EntryOf is the status.artwork entry an original object's index entry
// describes (ADR-0019 D13): its type, the source and source URL its
// metadata records, its digest and size, and when it was stored. false when
// the object's metadata is below events.ArtworkMetaVersion, or lacks a key
// the entry needs -- its writer backfills it when the item key asks.
func EntryOf(t catalogv1alpha1.ImageType, e objindex.Entry) (catalogv1alpha1.ArtworkEntry, bool) {
	m := e.Metadata
	if !MetaCurrentMap(m) {
		return catalogv1alpha1.ArtworkEntry{}, false
	}
	src := catalogv1alpha1.ArtworkSource(m[events.ArtworkMetaKeySource])
	if src != catalogv1alpha1.ArtworkSourceProvider && src != catalogv1alpha1.ArtworkSourceCustom {
		return catalogv1alpha1.ArtworkEntry{}, false
	}
	url := m[events.ArtworkMetaKeySourceURL]
	at, ok := ParseUpdatedAt(m)
	if url == "" || !ok || e.Digest == "" {
		return catalogv1alpha1.ArtworkEntry{}, false
	}
	return catalogv1alpha1.ArtworkEntry{
		Type: t, Source: src, SourceURL: url, Digest: e.Digest, SizeBytes: e.Size, UpdatedAt: metav1.NewTime(at),
	}, true
}

// RenditionsOf is every stored size of the item's variant of type t, whose
// index entry is e, with the URLs publicBase serves them at (ADR-0029 as
// amended 2026-12-02): the image itself, each width scaled from it (one
// scaled from an earlier image is passed over), and twin, the variant drawn
// for a client that shows it small ("" for none), narrowest first. nil with
// no public base: readers then ask the ui's /art.
func RenditionsOf(idx *objindex.Index, kind commonv1.MediaKind, uid types.UID, t catalogv1alpha1.ImageType,
	variant string, e objindex.Entry, twin, publicBase string,
) []catalogv1alpha1.ArtworkRendition {
	if publicBase == "" {
		return nil
	}
	var out []catalogv1alpha1.ArtworkRendition
	add := func(v string, x objindex.Entry) {
		if u := events.ArtworkURL(publicBase, x.Blob); u != "" {
			out = append(out, catalogv1alpha1.ArtworkRendition{
				Variant: v, Width: atoi32(x.Metadata[events.ArtworkMetaKeyWidth]),
				Height: atoi32(x.Metadata[events.ArtworkMetaKeyHeight]), URL: u,
			})
		}
	}
	for _, w := range RenditionWidths(t) {
		wv := events.ArtworkWidthVariant(variant, w)
		if x, ok := idx.Lookup(events.ArtworkKey(kind, uid, string(t), wv)); ok && x.Metadata[events.ArtworkMetaKeyRenditionOf] == e.Digest {
			add(wv, x)
		}
	}
	add(variant, e)
	if twin != "" {
		if x, ok := idx.Lookup(events.ArtworkKey(kind, uid, string(t), twin)); ok {
			add(twin, x)
		}
	}
	return out
}

func atoi32(s string) int32 {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 0 {
		return 0
	}
	return int32(n)
}

// originalTwin is the twin an original of type t may have: a poster's
// compact.
func originalTwin(t catalogv1alpha1.ImageType) string {
	if t == catalogv1alpha1.ImageTypePoster {
		return events.ArtworkVariantCompact
	}
	return ""
}

// EntriesFromIndex is status.artwork as the index's original objects of the
// item describe it, in the ImageType enum's order: only objects whose
// metadata is current (EntryOf), each with its renditions' URLs under
// publicBase. A lost bucket reads as no artwork at once.
func EntriesFromIndex(idx *objindex.Index, kind commonv1.MediaKind, uid types.UID, publicBase string) []catalogv1alpha1.ArtworkEntry {
	var out []catalogv1alpha1.ArtworkEntry
	for _, t := range ImageTypes {
		e, ok := idx.Lookup(events.ArtworkKey(kind, uid, string(t), events.ArtworkVariantOriginal))
		if !ok {
			continue
		}
		if entry, ok := EntryOf(t, e); ok {
			entry.Renditions = RenditionsOf(idx, kind, uid, t, events.ArtworkVariantOriginal, e, originalTwin(t), publicBase)
			out = append(out, entry)
		}
	}
	return out
}

// Entries is obj's status.artwork as the manager renders it (ADR-0019
// §7.1): EntriesFromIndex, except that a type whose object stands but whose
// metadata predates events.ArtworkMetaVersion keeps the entry status
// already records until its backfill lands -- the index cannot describe it,
// which is not the same as its being gone. false while the index has not
// synced: then nothing is known and status stands as it is. Each entry
// carries its renditions' URLs under publicBase.
func Entries(idx *objindex.Index, obj client.Object, publicBase string) ([]catalogv1alpha1.ArtworkEntry, bool) {
	if idx == nil || !idx.Synced() {
		return nil, false
	}
	it, err := ItemOf(obj)
	if err != nil {
		return nil, false
	}
	stored := Index(it.Entries)
	var out []catalogv1alpha1.ArtworkEntry
	for _, t := range ImageTypes {
		e, ok := idx.Lookup(events.ArtworkKey(it.Kind, obj.GetUID(), string(t), events.ArtworkVariantOriginal))
		if !ok {
			continue
		}
		if entry, ok := EntryOf(t, e); ok {
			entry.Renditions = RenditionsOf(idx, it.Kind, obj.GetUID(), t, events.ArtworkVariantOriginal, e, originalTwin(t), publicBase)
			out = append(out, entry)
			continue
		}
		if s, ok := stored[t]; ok {
			out = append(out, s)
		}
	}
	return out, true
}

// Object is what the index knows of one type's original, for the fetch
// plan.
type Object struct {
	Present bool
	// Current reports metadata at events.ArtworkMetaVersion; the fields
	// below are read only then.
	Current   bool
	Source    catalogv1alpha1.ArtworkSource
	SourceURL string
	Digest    string
	UpdatedAt metav1.Time
	// Unfit reports an original of a sized type stored before the current
	// FitVersion (Unfit): the plan fetches it again, to be fitted.
	Unfit bool
	// Title is the Source.TitleMark the original was stored under, "" for
	// none: the plan fetches a poster whose mark is not its source's.
	Title string
	// Titled reports a poster stored with its logo drawn, and Compact the
	// Source.CompactMark of its compact twin, "" when there is none: the
	// plan fetches a titled poster whose twin is not its source's.
	Titled  bool
	Compact string
}

// ObjectsFromIndex is what the index knows of each type's original of the
// item.
func ObjectsFromIndex(idx *objindex.Index, kind commonv1.MediaKind, uid types.UID) map[catalogv1alpha1.ImageType]Object {
	out := map[catalogv1alpha1.ImageType]Object{}
	for _, t := range ImageTypes {
		e, ok := idx.Lookup(events.ArtworkKey(kind, uid, string(t), events.ArtworkVariantOriginal))
		if !ok {
			continue
		}
		o := Object{Present: true, Digest: e.Digest, Unfit: Unfit(t, e.Metadata), Title: e.Metadata[events.ArtworkMetaKeyTitle]}
		if entry, ok := EntryOf(t, e); ok {
			o.Current, o.Source, o.SourceURL, o.UpdatedAt = true, entry.Source, entry.SourceURL, entry.UpdatedAt
		}
		if t == catalogv1alpha1.ImageTypePoster {
			o.Titled = e.Metadata[events.ArtworkMetaKeyTitled] == "true"
			if c, ok := idx.Lookup(events.ArtworkKey(kind, uid, string(t), events.ArtworkVariantCompact)); ok {
				o.Compact = c.Metadata[events.ArtworkMetaKeyCompact]
			}
		}
		out[t] = o
	}
	return out
}

// OverlayOf is status.overlay as the item's overlay object describes it
// (ADR-0019 §7.2): its profile, digest, inputs digest and update time. The
// entry is the index's, ok false when there is no overlay object; current
// false when its metadata predates events.ArtworkMetaVersion (the renderer
// backfills it), and the overlay is then nil. The entry carries its
// renditions' URLs under publicBase.
func OverlayOf(idx *objindex.Index, kind commonv1.MediaKind, uid types.UID, publicBase string) (overlay *catalogv1alpha1.OverlayEntry, e objindex.Entry, ok, current bool) {
	e, ok = idx.Lookup(events.ArtworkKey(kind, uid, string(catalogv1alpha1.ImageTypePoster), events.ArtworkVariantOverlay))
	if !ok {
		return nil, e, false, false
	}
	m := e.Metadata
	at, hasAt := ParseUpdatedAt(m)
	if !MetaCurrentMap(m) || !hasAt || m[events.ArtworkMetaKeyProfile] == "" || m[events.ArtworkMetaKeyRenderedFrom] == "" {
		return nil, e, true, false
	}
	return &catalogv1alpha1.OverlayEntry{
		ProfileRef:   m[events.ArtworkMetaKeyProfile],
		Digest:       e.Digest,
		RenderedFrom: m[events.ArtworkMetaKeyRenderedFrom],
		UpdatedAt:    metav1.NewTime(at),
		Renditions: RenditionsOf(idx, kind, uid, catalogv1alpha1.ImageTypePoster, events.ArtworkVariantOverlay, e,
			events.ArtworkVariantOverlayCompact, publicBase),
	}, e, true, true
}

// CompactOverlayOf is what the item's compact overlay object records it was
// drawn from (its Clustarr-Rendered-From), and whether there is one. It has
// no place in status: the overlay stage compares it with the plan's
// overlayplan.Compact.InputsDigest to say whether a render is due.
func CompactOverlayOf(idx *objindex.Index, kind commonv1.MediaKind, uid types.UID) (renderedFrom string, present bool) {
	e, ok := idx.Lookup(events.ArtworkKey(kind, uid, string(catalogv1alpha1.ImageTypePoster), events.ArtworkVariantOverlayCompact))
	if !ok {
		return "", false
	}
	return e.Metadata[events.ArtworkMetaKeyRenderedFrom], true
}

// ItemOfMeta names the item an artwork object belongs to, from its
// metadata: its media kind, namespace and name. false for an object whose
// metadata names none (stored before object metadata existed).
func ItemOfMeta(m map[string]string) (kind commonv1.MediaKind, namespace, name string, ok bool) {
	kind = commonv1.MediaKind(m[events.ArtworkMetaKeyKind])
	namespace, name = m[events.ArtworkMetaKeyNamespace], m[events.ArtworkMetaKeyName]
	return kind, namespace, name, kind != "" && name != ""
}
