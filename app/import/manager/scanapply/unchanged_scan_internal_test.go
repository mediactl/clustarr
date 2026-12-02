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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/mediafilespec"
	"github.com/mediactl/clustarr/app/import/mediafilespec/specwrite"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/library/ownership/observe"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestAnUnchangedRootsScanMovesNoVersion (the ADR-0025 batch, C5; the
// architect's condition on A1-17): a scheduled scan of a root whose files
// have not changed moves no MediaFile's version and writes nothing to the
// feed, so no key wakes -- through the real applier and the store, for an
// original file (recorded through import's spec writer) and for a
// transcoded one (handed to catalog once, then left alone). The scan
// before is the agent's: each observation names the MediaFile it read as
// its basis, as rescan's basisOf does.
func TestAnUnchangedRootsScanMovesNoVersion(t *testing.T) {
	ctx := t.Context()
	st := librarytest.Start(t).StoreWith(t, library.Options{Observer: observe.New(ownership.Default())})
	const ns = "media"
	root := &catalogv1alpha1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: ns, UID: "uid-root"},
		Spec:       catalogv1alpha1.RootFolderSpec{Path: "/data/media/movies"},
	}
	movie := func(name string) *catalogv1alpha1.Movie {
		return &catalogv1alpha1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name)},
			Spec:       catalogv1alpha1.MovieSpec{RootFolderRef: "movies"},
		}
	}
	inner := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(root, movie("heat"), movie("ronin")).Build()
	c := readwrite.NewClient(inner, st, false, k8s.DefaultFieldOwner)
	clock := time.Date(2026, 12, 2, 4, 0, 0, 0, time.UTC)
	a := &Applier{Client: c, Now: func() time.Time { return clock }}
	sch := st.SchemaFor(k8s.MustNewScheme(), &catalogv1alpha1.MediaFile{})
	require.NotNil(t, sch)

	mod := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	const heatPath, roninPath = "/data/media/movies/Heat (1995)/Heat.mkv", "/data/media/movies/Ronin (1998)/Ronin.mp4"
	heatName := k8s.ChildName("heat", "mediafile", heatPath)
	roninName := k8s.ChildName("ronin", "mediafile", roninPath)

	// The import that recorded each file: heat an original, ronin a
	// transcode's output (spec.original false), both by import's writer.
	_, err := specwrite.ApplyFacts(ctx, c, ns, heatName, "", commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"},
		heatPath, 9_000, mod, mediafilespec.Frozen{Original: new(true)})
	require.NoError(t, err)
	_, err = specwrite.ApplyFacts(ctx, c, ns, roninName, "", commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "ronin"},
		roninPath, 4_000, mod, mediafilespec.Frozen{Original: new(false)})
	require.NoError(t, err)

	read := func(name string) *catalogv1alpha1.MediaFile {
		t.Helper()
		var mf catalogv1alpha1.MediaFile
		require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &mf))
		return &mf
	}
	// scan is one scheduled scan of the root: every file present, as the
	// walk saw it, against the MediaFile the walk read.
	scan := func(uid string, roninSize int64) {
		t.Helper()
		for _, f := range []struct {
			item, name, path string
			size             int64
		}{{"heat", heatName, heatPath, 9_000}, {"ronin", roninName, roninPath, roninSize}} {
			mf := read(f.name)
			require.NoError(t, a.Apply(ctx, schema.ScanObservation{
				Scan:       schema.Ref{Namespace: ns, Name: "movies-scheduled", UID: uid},
				RootFolder: schema.Ref{Namespace: ns, Name: "movies"},
				Kind:       schema.ScanObservationPresent,
				Path:       f.path, SizeBytes: f.size, ModTime: mod,
				Attribution: &schema.ScanAttribution{Kind: string(commonv1.MediaKindMovie), Name: f.item},
				Basis: &schema.MediaFileBasis{
					Name: mf.Name, UID: string(mf.UID), ResourceVersion: mf.ResourceVersion,
					Path: mf.Spec.Path, SpecHash: mediafilespec.SpecHash(mf.Spec),
				},
				SeenAt: clock,
			}))
		}
	}

	// The first scan after the transcode sees ronin's new size: it is
	// handed to catalog once (the observed fingerprint).
	scan("scan-1", 4_100)
	assert.Equal(t, mediafilespec.ObservedFingerprint(4_100, mod), read(roninName).Annotations[mediafilespec.AnnotationObservedFingerprint])
	heatRV, roninRV := read(heatName).ResourceVersion, read(roninName).ResourceVersion
	head, err := st.Head(ctx, sch)
	require.NoError(t, err)

	// A day on, the root's next scheduled scan finds both unchanged.
	clock = clock.Add(24 * time.Hour)
	scan("scan-2", 4_100)
	assert.Equal(t, heatRV, read(heatName).ResourceVersion, "an unchanged original takes no version")
	assert.Equal(t, roninRV, read(roninName).ResourceVersion, "an unchanged transcoded file takes no version")
	changes, next, err := st.Changes(ctx, sch, head)
	require.NoError(t, err)
	assert.Empty(t, changes, "the scan writes nothing to the feed, so no key wakes")
	assert.Equal(t, head, next)
}
