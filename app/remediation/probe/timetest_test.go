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

package probe_test

import (
	"io/fs"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/mediafile"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/probestore"
)

type fileInfo struct {
	size int64
	mod  time.Time
}

func (f fileInfo) Name() string       { return "f.mkv" }
func (f fileInfo) Size() int64        { return f.size }
func (f fileInfo) Mode() fs.FileMode  { return 0o644 }
func (f fileInfo) ModTime() time.Time { return f.mod }
func (f fileInfo) IsDir() bool        { return false }
func (f fileInfo) Sys() any           { return nil }

// The probe's time test: a request in flight that the stream holds plans
// the same, asking and publishing nothing, at every moment up to the due
// time it named (the resumable-reconcile design §5; the architect's ruling
// on set 16b's start, whose start-up pass republished one).
func TestAPendingProbePlansTheSameUntilItsDueTime(t *testing.T) {
	const path, size = "/data/media/movies/Heat (1995)/Heat (1995).mkv", int64(8 << 30)
	mod := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	now := mod.Add(time.Hour)
	mf := &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "media", UID: "uid-heat"},
		Spec:       catalogv1alpha1.MediaFileSpec{Path: path, SizeBytes: size, ModTime: metav1.NewTime(mod)},
	}
	in := mediafile.ProbeInput{File: mf, Prev: &mf.Status, Path: path, Info: fileInfo{size, mod}, Read: true, Now: metav1.NewTime(now)}
	first := mediafile.PlanProbe(in, mf.Status.DeepCopy())
	require.NotNil(t, first.Request, "setup: a never-probed file is asked")
	rec := probestore.NewRequest(*first.Request, in.Record, now)
	plan := func(at time.Time) (bool, time.Time) {
		in := in
		in.Now, in.Record, in.TaskStored = metav1.NewTime(at), probestore.Current{Record: rec, OK: true}, new(true)
		o := mediafile.PlanProbe(in, mf.Status.DeepCopy())
		return o.Request != nil || o.Republish != nil, o.Due
	}
	windows := []time.Duration{mediafile.ProbeRequestTimeoutHigh, mediafile.ProbeRepublishWindow, mediafile.RecheckInterval}
	n, err := remediationtest.HoldsAcross(now.Add(time.Second), []time.Time{now, mod}, windows, plan)
	require.NoError(t, err)
	t.Logf("read %d times", n)
}
