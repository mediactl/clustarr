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
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// What a person asks of a download is written as the grab lifecycle reads
// it (ADR-0019 §6.10): the standing lists keep the other entries, and a
// one-shot request opens with the time it was asked.
func TestADownloadRequestIsTheAnnotationTheLifecycleReads(t *testing.T) {
	at := time.UnixMilli(1796200000123)

	for _, c := range []struct {
		current, id string
		paused      bool
		want        *string
	}{
		{"", "d1", true, ptr.To("d1")},
		{"d1", "d2", true, ptr.To("d1,d2")},
		{"d1, d2", "d1", true, ptr.To("d2,d1")}, // not twice
		{"d1,d2", "d1", false, ptr.To("d2")},
		{"d2", "d2", false, nil}, // the last one out clears the annotation
		{"", "d9", false, nil},
	} {
		got, err := PausedIntent(c.current, c.id, c.paused)
		require.NoError(t, err)
		assert.Equal(t, c.want, got, "%q %s %v", c.current, c.id, c.paused)
	}

	got, err := PriorityIntent("d1=low,d2=high", "d1", pb.DownloadPriority_DOWNLOAD_PRIORITY_HIGH)
	require.NoError(t, err)
	assert.Equal(t, ptr.To("d2=high,d1=high"), got, "an entry's priority is set once, the others' kept")
	_, err = PriorityIntent("", "d1", pb.DownloadPriority_DOWNLOAD_PRIORITY_UNSPECIFIED)
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)

	v, err := RemoveIntent(at, "d1", true, true)
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 d1 data blocklist", v)
	v, err = RemoveIntent(at, "d1", false, false)
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 d1", v)
	assert.True(t, catalogv1.ValidNonce("1796200000123"), "the nonce is one the lifecycle takes")

	v, err = ResumeIntent(at, "d1")
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 d1", v)

	v, err = ImportIntent(at, "d1", pb.MediaKind_MEDIA_KIND_MOVIE, "ronin-8195", true)
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 d1 target=movie/ronin-8195 override", v)
	v, err = ImportIntent(at, "d1", pb.MediaKind_MEDIA_KIND_UNSPECIFIED, "", false)
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 d1", v)
	for name, c := range map[string]struct {
		kind   pb.MediaKind
		target string
	}{
		"a kind and no id":  {pb.MediaKind_MEDIA_KIND_MOVIE, ""},
		"an id and no kind": {pb.MediaKind_MEDIA_KIND_UNSPECIFIED, "ronin"},
		"a path":            {pb.MediaKind_MEDIA_KIND_MOVIE, "a/b"},
	} {
		_, err = ImportIntent(at, "d1", c.kind, c.target, false)
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", name, err)
	}

	v, err = UnblockIntent(at, "abcdef0123", "", "", false)
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 abcdef0123", v)
	v, err = UnblockIntent(at, "", "geek", "guid-1", true)
	require.NoError(t, err)
	assert.Equal(t, "1796200000123 geek/guid-1 global", v)
	for name, c := range map[string][3]string{
		"nothing": {"", "", ""}, "both": {"abc", "geek", "guid"}, "half": {"", "geek", ""}, "a space": {"ab c", "", ""},
	} {
		_, err = UnblockIntent(at, c[0], c[1], c[2], false)
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", name, err)
	}

	// An id the annotations' lists would cut in two is refused.
	for _, bad := range []string{"", "a,b", "a b", "a=b"} {
		_, err = PausedIntent("", bad, true)
		assert.True(t, apierrors.IsBadRequest(err), "%q: %v", bad, err)
		_, err = RemoveIntent(at, bad, false, false)
		assert.True(t, apierrors.IsBadRequest(err), "%q: %v", bad, err)
	}

	patch, err := AnnotationPatch(catalogv1.AnnotationDownloadPaused, ptr.To("d1"), "41")
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"41","annotations":{"download.clustarr.io/paused":"d1"}}}`, string(patch))
	patch, err = AnnotationPatch(catalogv1.AnnotationDownloadPaused, nil, "")
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"annotations":{"download.clustarr.io/paused":null}}}`, string(patch))
}

// The kinds that hold downloads are the six an item's grabs are kept on;
// an episode's are its Series'.
func TestDownloadsAreKeptOnTheItemsThatOwnThem(t *testing.T) {
	assert.Equal(t, []pb.MediaKind{
		pb.MediaKind_MEDIA_KIND_MOVIE, pb.MediaKind_MEDIA_KIND_SERIES, pb.MediaKind_MEDIA_KIND_ALBUM,
		pb.MediaKind_MEDIA_KIND_BOOK, pb.MediaKind_MEDIA_KIND_AUDIOBOOK, pb.MediaKind_MEDIA_KIND_COMIC,
	}, GrabOwners())
	gvk, err := GrabOwner(pb.MediaKind_MEDIA_KIND_ALBUM)
	require.NoError(t, err)
	assert.Equal(t, "Album", gvk.Kind)
	_, err = GrabOwner(pb.MediaKind_MEDIA_KIND_EPISODE)
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)
	assert.Contains(t, err.Error(), "a episode holds no downloads")

	every, err := DownloadPhaseNames(nil)
	require.NoError(t, err)
	assert.Len(t, every, len(downloadPhases))
	some, err := DownloadPhaseNames([]pb.DownloadPhase{pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, pb.DownloadPhase_DOWNLOAD_PHASE_FAILED})
	require.NoError(t, err)
	assert.Equal(t, []string{"Downloading", "Failed"}, some)
	_, err = DownloadPhaseNames([]pb.DownloadPhase{77})
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)
}

// A grab of a search's results is the search's list of guids with these
// added, each once, at the version the search was read at.
func TestAGrabAddsToTheSearchsList(t *testing.T) {
	search := &catalogv1.Search{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "8"}, Spec: catalogv1.SearchSpec{Grab: []string{"a"}}}
	patch, err := GrabPatch(search, []string{"b", "a", "c"}, false)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"8"},"spec":{"grab":["a","b","c"]}}`, string(patch))
	patch, err = GrabPatch(search, []string{"b"}, true)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"8"},"spec":{"grab":["a","b"],"override":true}}`, string(patch))
	assert.Equal(t, []string{"a"}, search.Spec.Grab, "the search read is not changed")
	_, err = GrabPatch(search, nil, false)
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)
	_, err = GrabPatch(search, []string{""}, false)
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)

	// A grab asked again changes nothing, unless it now asks past a
	// rejection the search was not asked past.
	assert.True(t, Grabbed(search, []string{"a"}, false))
	assert.False(t, Grabbed(search, []string{"a", "b"}, false))
	assert.False(t, Grabbed(search, []string{"a"}, true))
	assert.False(t, Grabbed(search, nil, false))
	search.Spec.Override = true
	assert.True(t, Grabbed(search, []string{"a"}, true))
}

// A search takes as many grabs as its list holds (the CRD's MaxItems): one
// more is refused here, with a reason a person can read, where the
// apiserver would refuse the whole write.
func TestASearchTakesFiftyGrabs(t *testing.T) {
	crd, err := os.ReadFile("../../../config/crd/bases/catalog.clustarr.io_searches.yaml")
	require.NoError(t, err)
	bound := regexp.MustCompile(`(?s)\n              grab:\n.*?\n                maxItems: (\d+)\n`).FindSubmatch(crd)
	require.NotNil(t, bound, "the Search CRD bounds spec.grab")
	assert.Equal(t, strconv.Itoa(MaxGrabs), string(bound[1]))

	search := &catalogv1.Search{ObjectMeta: metav1.ObjectMeta{Name: "heat-x"}}
	for i := range MaxGrabs - 1 {
		search.Spec.Grab = append(search.Spec.Grab, "g"+strconv.Itoa(i))
	}
	_, err = GrabPatch(search, []string{"one-more"}, false)
	require.NoError(t, err)
	_, err = GrabPatch(search, []string{"one-more", "two-more"}, false)
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)
	_, err = GrabPatch(search, []string{"g0", "one-more"}, false)
	assert.NoError(t, err, "one already asked for takes no place")
}

// A channel's edit is a merge patch of what it names: a setting named
// empty is removed from the channel -- null, which the playlist's value
// then stands in for, and never an empty string the channel's schema may
// refuse -- at the version the channel was read at.
func TestAChannelEditIsAPatchOfWhatItNames(t *testing.T) {
	patch, err := ChannelEditPatch(&pb.IptvChannelEdit{Id: "espn", Generation: 2, Name: ptr.To(""), Group: ptr.To("Sports")}, "41")
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"41"},"spec":{"name":null,"group":"Sports"}}`, string(patch))
	patch, err = ChannelEditPatch(&pb.IptvChannelEdit{Id: "espn", Generation: 2}, "")
	require.NoError(t, err)
	assert.JSONEq(t, `{"spec":{}}`, string(patch), "an edit that names nothing changes nothing")
}
