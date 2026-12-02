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
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// What a person asks of a download is an annotation on the item that owns
// it (ADR-0019 §6.10; the forms are api/catalog's download annotations',
// parsed by app/grab/lifecycle): two standing lists, of the paused entries
// and of the entries' priorities, and four one-shot requests that open with
// a nonce.

var _ = enum[commonv1.DownloadPriority, pb.DownloadPriority](
	commonv1.DownloadPriorityHigh, commonv1.DownloadPriorityNormal, commonv1.DownloadPriorityLow)

// grabOwners are the kinds an item's grabs are kept on: an episode's are
// its Series', an issue's its Comic's.
var grabOwners = map[pb.MediaKind]schema.GroupVersionKind{
	pb.MediaKind_MEDIA_KIND_MOVIE:     catalogv1.GroupVersion.WithKind("Movie"),
	pb.MediaKind_MEDIA_KIND_SERIES:    catalogv1.GroupVersion.WithKind("Series"),
	pb.MediaKind_MEDIA_KIND_ALBUM:     catalogv1.GroupVersion.WithKind("Album"),
	pb.MediaKind_MEDIA_KIND_BOOK:      catalogv1.GroupVersion.WithKind("Book"),
	pb.MediaKind_MEDIA_KIND_AUDIOBOOK: catalogv1.GroupVersion.WithKind("Audiobook"),
	pb.MediaKind_MEDIA_KIND_COMIC:     catalogv1.GroupVersion.WithKind("Comic"),
}

// GrabOwner is the kind of object a download of an item of kind is kept
// on, refused for a kind that holds none.
func GrabOwner(kind pb.MediaKind) (schema.GroupVersionKind, error) {
	gvk, ok := grabOwners[kind]
	if !ok {
		return gvk, apierrors.NewBadRequest(fmt.Sprintf(
			"a %s holds no downloads: they are its movie's, series', album's, book's, audiobook's or comic's", kindWord(kind)))
	}
	return gvk, nil
}

// GrabOwners are the kinds that hold downloads, in the enum's order.
func GrabOwners() []pb.MediaKind {
	out := make([]pb.MediaKind, 0, len(grabOwners))
	for k := range grabOwners {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func kindWord(kind pb.MediaKind) string {
	if name := EnumName[commonv1.MediaKind](kind); name != "" {
		return name
	}
	return "kind " + strconv.Itoa(int(kind))
}

// DownloadPhaseNames are the phases a list of downloads picks, as an item
// records them: every phase for none named.
func DownloadPhaseNames(phases []pb.DownloadPhase) ([]string, error) {
	var out []string
	if len(phases) == 0 {
		for name := range downloadPhases {
			out = append(out, string(name))
		}
		slices.Sort(out)
		return out, nil
	}
	for _, p := range phases {
		name := nameOf(downloadPhases, p)
		if name == "" {
			return nil, apierrors.NewBadRequest(fmt.Sprintf("phase %d is no phase of a download", p))
		}
		out = append(out, name)
	}
	return out, nil
}

// entry holds a download's id to what the annotations can carry: their
// lists are cut at commas and spaces, and a priority at its equals sign.
func entry(id string) error {
	if id == "" || strings.ContainsAny(id, ", \t\n=") {
		return apierrors.NewBadRequest(fmt.Sprintf("%q is not a download's id", id))
	}
	return nil
}

// nonce is a one-shot request's: the time it was asked, in milliseconds.
func nonce(now time.Time) string { return strconv.FormatInt(now.UnixMilli(), 10) }

func listed(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
}

func standing(entries []string) *string {
	if len(entries) == 0 {
		return nil
	}
	v := strings.Join(entries, ",")
	return &v
}

// PausedIntent is the list of paused downloads with id in it, or out of
// it: nil for a list with nothing left, which clears the annotation.
func PausedIntent(current, id string, paused bool) (*string, error) {
	if err := entry(id); err != nil {
		return nil, err
	}
	ids := slices.DeleteFunc(listed(current), func(e string) bool { return e == id })
	if paused {
		ids = append(ids, id)
	}
	return standing(ids), nil
}

// PriorityIntent is the list of priorities with id's set.
func PriorityIntent(current, id string, p pb.DownloadPriority) (*string, error) {
	if err := entry(id); err != nil {
		return nil, err
	}
	name := EnumName[commonv1.DownloadPriority](p)
	if name == "" {
		return nil, apierrors.NewBadRequest("a priority is high, normal or low")
	}
	kv := slices.DeleteFunc(listed(current), func(e string) bool {
		of, _, _ := strings.Cut(e, "=")
		return of == id
	})
	return standing(append(kv, id+"="+name)), nil
}

// RemoveIntent asks for a download to be removed.
func RemoveIntent(now time.Time, id string, data, blocklist bool) (string, error) {
	if err := entry(id); err != nil {
		return "", err
	}
	v := nonce(now) + " " + id
	if data {
		v += " data"
	}
	if blocklist {
		v += " blocklist"
	}
	return v, nil
}

// ResumeIntent asks for a download held for its health to go on.
func ResumeIntent(now time.Time, id string) (string, error) {
	if err := entry(id); err != nil {
		return "", err
	}
	return nonce(now) + " " + id, nil
}

// ImportIntent asks for a completed download to be imported again, as the
// item target names when it names one.
func ImportIntent(now time.Time, id string, targetKind pb.MediaKind, target string, override bool) (string, error) {
	if err := entry(id); err != nil {
		return "", err
	}
	v := nonce(now) + " " + id
	if targetKind != pb.MediaKind_MEDIA_KIND_UNSPECIFIED || target != "" {
		kind := EnumName[commonv1.MediaKind](targetKind)
		if kind == "" || target == "" || strings.ContainsAny(target, " /\t\n") {
			return "", apierrors.NewBadRequest("an import's target is an item: its kind and its id")
		}
		v += " target=" + kind + "/" + target
	}
	if override {
		v += " override"
	}
	return v, nil
}

// UnblockIntent asks for a release to be taken off the blocklist: named by
// its info hash, or by its indexer and guid.
func UnblockIntent(now time.Time, infoHash, indexer, guid string, global bool) (string, error) {
	release := infoHash
	switch {
	case infoHash != "" && (indexer != "" || guid != ""):
		return "", apierrors.NewBadRequest("a release is named by its info hash, or by its indexer and guid: not both")
	case infoHash == "":
		if indexer == "" || guid == "" {
			return "", apierrors.NewBadRequest("a release is named by its info hash, or by its indexer and guid")
		}
		release = indexer + "/" + guid
	}
	if strings.ContainsAny(release, " \t\n") {
		return "", apierrors.NewBadRequest("a release's name holds no space")
	}
	v := nonce(now) + " " + release
	if global {
		v += " global"
	}
	return v, nil
}

// AnnotationPatch is the merge patch that sets one annotation, or clears
// it for nil, applied only to version when one is given.
func AnnotationPatch(key string, value *string, version string) ([]byte, error) {
	meta := map[string]any{"annotations": map[string]any{key: value}}
	if version != "" {
		meta["resourceVersion"] = version
	}
	return json.Marshal(map[string]any{"metadata": meta})
}
