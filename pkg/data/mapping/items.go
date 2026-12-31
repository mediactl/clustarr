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

package mapping

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// items are the kinds of item of the library, each with the kind of object
// that holds one.
var items = map[pb.MediaKind]schema.GroupVersionKind{
	pb.MediaKind_MEDIA_KIND_MOVIE:     catalogv1.GroupVersion.WithKind("Movie"),
	pb.MediaKind_MEDIA_KIND_SERIES:    catalogv1.GroupVersion.WithKind("Series"),
	pb.MediaKind_MEDIA_KIND_EPISODE:   catalogv1.GroupVersion.WithKind("Episode"),
	pb.MediaKind_MEDIA_KIND_ARTIST:    catalogv1.GroupVersion.WithKind("Artist"),
	pb.MediaKind_MEDIA_KIND_ALBUM:     catalogv1.GroupVersion.WithKind("Album"),
	pb.MediaKind_MEDIA_KIND_AUTHOR:    catalogv1.GroupVersion.WithKind("Author"),
	pb.MediaKind_MEDIA_KIND_BOOK:      catalogv1.GroupVersion.WithKind("Book"),
	pb.MediaKind_MEDIA_KIND_AUDIOBOOK: catalogv1.GroupVersion.WithKind("Audiobook"),
	pb.MediaKind_MEDIA_KIND_COMIC:     catalogv1.GroupVersion.WithKind("Comic"),
	pb.MediaKind_MEDIA_KIND_ISSUE:     catalogv1.GroupVersion.WithKind("Issue"),
}

// Item is the kind of object an item of kind is, refused for a kind that
// is none.
func Item(kind pb.MediaKind) (schema.GroupVersionKind, error) {
	gvk, ok := items[kind]
	if !ok {
		return gvk, apierrors.NewBadRequest(fmt.Sprintf("%s is no kind of item of the library", kindWord(kind)))
	}
	return gvk, nil
}

// Items are the kinds of item, in the enum's order.
func Items() []pb.MediaKind {
	out := make([]pb.MediaKind, 0, len(items))
	for k := range items {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// mediaKind is a kind as the library's objects name it.
func mediaKind(kind pb.MediaKind) commonv1.MediaKind {
	return commonv1.MediaKind(EnumName[commonv1.MediaKind](kind))
}

// Deletable is the kind of object a removal of an item of kind is asked
// of. An episode and an issue are refused: they go with their parent
// (catalogv1.DeletableKinds).
func Deletable(kind pb.MediaKind) (schema.GroupVersionKind, error) {
	gvk, err := Item(kind)
	if err != nil {
		return gvk, err
	}
	if !slices.Contains(catalogv1.DeletableKinds(), mediaKind(kind)) {
		return gvk, apierrors.NewBadRequest(fmt.Sprintf("a %s is deleted with its parent", kindWord(kind)))
	}
	return gvk, nil
}

// refreshed are the kinds with metadata of their own a provider is asked
// for: every kind but the two leaves a parent's fetch fills.
var refreshed = map[pb.MediaKind]bool{
	pb.MediaKind_MEDIA_KIND_MOVIE: true, pb.MediaKind_MEDIA_KIND_SERIES: true,
	pb.MediaKind_MEDIA_KIND_ARTIST: true, pb.MediaKind_MEDIA_KIND_ALBUM: true,
	pb.MediaKind_MEDIA_KIND_AUTHOR: true, pb.MediaKind_MEDIA_KIND_BOOK: true,
	pb.MediaKind_MEDIA_KIND_AUDIOBOOK: true, pb.MediaKind_MEDIA_KIND_COMIC: true,
}

// Refreshable is the kind of object a refresh of an item of kind's
// metadata is asked of, refused for an episode and an issue.
func Refreshable(kind pb.MediaKind) (schema.GroupVersionKind, error) {
	gvk, err := Item(kind)
	if err != nil {
		return gvk, err
	}
	if !refreshed[kind] {
		return gvk, apierrors.NewBadRequest(fmt.Sprintf(
			"a %s has no metadata of its own to refresh; refresh its parent", kindWord(kind)))
	}
	return gvk, nil
}

// CancelDeletePatch is the merge patch that withdraws a removal: the
// request, its exclusion and any refusal, cleared.
func CancelDeletePatch() ([]byte, error) {
	return json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{
		catalogv1.AnnotationDelete:             nil,
		catalogv1.AnnotationDeleteAddExclusion: nil,
		catalogv1.AnnotationDeleteError:        nil,
	}}})
}

// Unmonitored says a series is set not to be monitored: the one a person
// switching it on means the seasons of too. One that says nothing is
// monitored.
func Unmonitored(m *catalogv1.Series) bool {
	return m.Spec.Monitored != nil && !*m.Spec.Monitored
}

// AllSeasonsMonitored are a series' seasons with every one but the
// specials monitored: the ones it sets, and the ones only its provider
// names. The specials stay as they are set.
func AllSeasonsMonitored(m *catalogv1.Series) []catalogv1.SeasonSpec {
	byNumber := map[int32]catalogv1.SeasonSpec{}
	for _, s := range m.Spec.Seasons {
		byNumber[s.Number] = s
	}
	for _, s := range m.Status.Seasons {
		if _, ok := byNumber[s.Number]; !ok && s.Number != 0 {
			byNumber[s.Number] = catalogv1.SeasonSpec{Number: s.Number}
		}
	}
	out := make([]catalogv1.SeasonSpec, 0, len(byNumber))
	for n, s := range byNumber {
		if n != 0 {
			s.Monitored = ptr.To(true)
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b catalogv1.SeasonSpec) int { return int(a.Number - b.Number) })
	return out
}

// MonitorSeriesPatch is the merge patch that monitors a series and its
// seasons, of the series as it was read.
func MonitorSeriesPatch(m *catalogv1.Series) ([]byte, error) {
	return versioned(map[string]any{"spec": map[string]any{
		"monitored": true, "seasons": AllSeasonsMonitored(m),
	}}, m.ResourceVersion)
}

// AnnotationAssign is the annotation of a scan that assigns what it finds
// to one item, in the grammar the import worker parses
// (app/import/importtarget, which TestAnAssignmentIsWhatTheImporterParses
// holds this to).
const AnnotationAssign = "catalog.clustarr.io/import-target"

// keyed are the kinds an assignment names a child of by a key.
var keyed = map[pb.MediaKind]bool{pb.MediaKind_MEDIA_KIND_SERIES: true, pb.MediaKind_MEDIA_KIND_COMIC: true}

// AssignTarget is the item a scan assigns files to, as its annotation
// carries it: "<kind>/<name>", and "/<key>" for one episode of a series or
// one issue of a comic.
func AssignTarget(ref *pb.MediaRef) (string, error) {
	kind := ref.GetKind()
	if _, err := Item(kind); err != nil {
		return "", err
	}
	if ref.GetTrack() != "" {
		return "", apierrors.NewBadRequest("a file is assigned to an album, which places it among its tracks")
	}
	name := ref.GetName()
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return "", apierrors.NewBadRequest(fmt.Sprintf("%q is not the id of an item: %s", name, strings.Join(errs, "; ")))
	}
	target := string(mediaKind(kind)) + "/" + name
	switch keys := ref.GetKeys(); {
	case len(keys) == 0:
	case len(keys) > 1:
		return "", apierrors.NewBadRequest("files are assigned to one episode or one issue at a time")
	case !keyed[kind]:
		return "", apierrors.NewBadRequest(fmt.Sprintf(
			"only a series or a comic is assigned by a key; a %s has no episodes or issues", kindWord(kind)))
	default:
		if errs := validation.IsDNS1123Subdomain(keys[0]); len(errs) > 0 {
			return "", apierrors.NewBadRequest(fmt.Sprintf("%q is not the id of an episode or an issue: %s", keys[0], strings.Join(errs, "; ")))
		}
		target += "/" + keys[0]
	}
	return target, nil
}

// MergeArtwork is current with set's entries replacing those of the same
// type, set's order first.
func MergeArtwork(current, set []catalogv1.ArtworkOverride) []catalogv1.ArtworkOverride {
	out := append([]catalogv1.ArtworkOverride(nil), set...)
	for _, c := range current {
		if !slices.ContainsFunc(set, func(n catalogv1.ArtworkOverride) bool { return n.Type == c.Type }) {
			out = append(out, c)
		}
	}
	return out
}

// MergeSeasonArtwork is current with set's entries replacing those of the
// same season, episode and type.
func MergeSeasonArtwork(current, set []catalogv1.SeasonArtworkOverride) []catalogv1.SeasonArtworkOverride {
	out := append([]catalogv1.SeasonArtworkOverride(nil), set...)
	for _, c := range current {
		if !slices.ContainsFunc(set, func(n catalogv1.SeasonArtworkOverride) bool { return sameSeasonImage(n, c) }) {
			out = append(out, c)
		}
	}
	return out
}

// SetArtwork is current with change in the place of the override of its
// type; a change with no URL takes that override out.
func SetArtwork(current []catalogv1.ArtworkOverride, change catalogv1.ArtworkOverride) []catalogv1.ArtworkOverride {
	if change.URL != "" {
		return MergeArtwork(current, []catalogv1.ArtworkOverride{change})
	}
	return slices.DeleteFunc(slices.Clone(current), func(c catalogv1.ArtworkOverride) bool { return c.Type == change.Type })
}

// SetSeasonArtwork is SetArtwork of a season's or an episode's image.
func SetSeasonArtwork(current []catalogv1.SeasonArtworkOverride, change catalogv1.SeasonArtworkOverride) []catalogv1.SeasonArtworkOverride {
	if change.URL != "" {
		return MergeSeasonArtwork(current, []catalogv1.SeasonArtworkOverride{change})
	}
	return slices.DeleteFunc(slices.Clone(current), func(c catalogv1.SeasonArtworkOverride) bool { return sameSeasonImage(c, change) })
}

func sameSeasonImage(a, b catalogv1.SeasonArtworkOverride) bool {
	if a.Season != b.Season || a.Type != b.Type || (a.Episode == nil) != (b.Episode == nil) {
		return false
	}
	return a.Episode == nil || *a.Episode == *b.Episode
}

// ArtworkPatch is the merge patch that sets an item's artwork overrides --
// and a series' seasons', when seasons is not nil -- of the item as it was
// read: a merge patch replaces a list whole.
func ArtworkPatch(artwork []catalogv1.ArtworkOverride, seasons []catalogv1.SeasonArtworkOverride, version string) ([]byte, error) {
	spec := map[string]any{"artwork": artwork}
	if seasons != nil {
		spec["seasonArtwork"] = seasons
	}
	return versioned(map[string]any{"spec": spec}, version)
}
