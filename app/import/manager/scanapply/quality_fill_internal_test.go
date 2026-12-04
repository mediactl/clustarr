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
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// A recorded album file that froze with no quality takes the one a full
// scan settles, even when the file itself is unchanged (2026-12-03: every
// VBR MP3 froze as unknown, 1,183 album files on talos), and a file that has
// a quality keeps it whatever a scan says: a frozen quality is never
// re-decided.
func TestAScanSettlesARecordedFilesMissingQualityOnly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 7, 0, 0, 0, time.UTC)
	music := &catalogv1alpha1.RootFolder{
		Namespace: "music", Name: "music",
		Spec: catalogv1alpha1.RootFolderSpec{Path: "/data/media/music", Kind: catalogv1alpha1.RootFolderKindMusic, Defaults: catalogv1alpha1.RootDefaults{QualityProfileRef: "music-standard"}},
	}
	album := &catalogv1alpha1.Album{
		Namespace: "music", Name: "animals",
		Spec: catalogv1alpha1.AlbumSpec{ArtistRef: "pink-floyd", ReleaseGroupID: "rg"},
	}
	artist := &catalogv1alpha1.Artist{
		Namespace: "music", Name: "pink-floyd",
		Spec: catalogv1alpha1.ArtistSpec{MusicBrainzID: "pf", QualityProfileRef: "music-standard", RootFolderRef: "music"},
	}
	record := func(name, path string, q commonv1.Quality) *catalogv1alpha1.MediaFile {
		return &catalogv1alpha1.MediaFile{
			Namespace: "music", Name: name,
			Spec: catalogv1alpha1.MediaFileSpec{
				MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAlbum, Name: "animals", Track: "dogs"},
				Path:     path, SizeBytes: 1, ModTime: metav1.NewTime(now), Quality: q,
			},
		}
	}
	unknownPath, knownPath := "/data/media/music/Pink Floyd/Animals/02 Dogs.mp3", "/data/media/music/Pink Floyd/Animals/03 Pigs.mp3"
	unknown := record(k8s.ChildName("animals", "mediafile", unknownPath), unknownPath, commonv1.Quality{})
	known := record(k8s.ChildName("animals", "mediafile", knownPath), knownPath, commonv1.Quality{Name: "High"})
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(ctx, events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(music, album, artist, unknown, known).Build()
	a := &Applier{Client: c, Reader: c, APIReader: c, Bus: bus, Now: func() time.Time { return now }}
	observe := func(path string, q *commonv1.Quality) {
		t.Helper()
		var frozen *schema.FrozenFields
		if q != nil {
			frozen = &schema.FrozenFields{Quality: q}
		}
		require.NoError(t, a.Apply(ctx, schema.ScanObservation{
			Scan:       schema.Ref{Namespace: "music", Name: "scan", UID: "scan-uid"},
			RootFolder: schema.Ref{Namespace: "music", Name: "music"},
			Kind:       schema.ScanObservationPresent, Path: path, SizeBytes: 1, ModTime: now,
			Attribution: &schema.ScanAttribution{Kind: string(commonv1.MediaKindAlbum), Name: "animals", Track: "dogs", Evidence: "recorded"},
			Frozen:      frozen, SeenAt: now,
		}))
	}
	get := func(name string) catalogv1alpha1.MediaFile {
		t.Helper()
		var got catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "music", Name: name}, &got))
		return got
	}

	observe(unknownPath, nil)
	assert.Equal(t, commonv1.Quality{}, get(unknown.Name).Spec.Quality, "a scan that settles nothing leaves it unknown")

	v0 := commonv1.Quality{Name: "High"}
	observe(unknownPath, &v0)
	assert.Equal(t, v0, get(unknown.Name).Spec.Quality, "the unchanged file takes the quality the scan settled")

	poor := commonv1.Quality{Name: "Poor"}
	observe(knownPath, &poor)
	assert.Equal(t, commonv1.Quality{Name: "High"}, get(known.Name).Spec.Quality, "a frozen quality is never re-decided")
}
