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

package admission

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// RebuildInputs is what a rebuild reads.
type RebuildInputs struct {
	APIReader  client.Reader // quorum reads
	Cache      client.Reader // the backlog scan's key reads (k8s.Keys): the manager's client, from the store
	Namespaces []string      // empty: all
	// Eligible is the backlog scan's test (§5.6 step 3); nil scans nothing.
	Eligible func(ctx context.Context, mf *catalogv1alpha1.MediaFile) *transcodeplan.Eligibility
}

var windowPhases = []catalogv1alpha1.TranscodePhase{
	catalogv1alpha1.TranscodePhasePending, catalogv1alpha1.TranscodePhasePlanned,
	catalogv1alpha1.TranscodePhaseQueued, catalogv1alpha1.TranscodePhaseRunning, catalogv1alpha1.TranscodePhaseSwapping,
}

// Rebuild is the first pass's quorum read (§5.6): seven server-filtered
// Lists through the APIReader on the selectable status.transcode.phase and
// status.graft.phase (five transcode window phases, two graft phases), then
// the backlog scan, then rebuilt -- no grant is issued before it. The cache
// may not yet hold the previous leader's last writes when the lease changes
// hands; the store does (D6). It is a start's one read: there is no timed
// resync (the ADR-0025 batch, E5) -- the pacer's audit lane passes every
// file once an audit period, and each pass hands the ledger its view.
func (l *Ledger) Rebuild(ctx context.Context, in RebuildInputs) error {
	seen := map[types.NamespacedName]bool{}
	list := func(ns, field, value string) error {
		var list catalogv1alpha1.MediaFileList
		opts := []client.ListOption{client.MatchingFields{field: value}}
		if ns != "" {
			opts = append(opts, client.InNamespace(ns))
		}
		if err := in.APIReader.List(ctx, &list, opts...); err != nil {
			return fmt.Errorf("admission: rebuild: list MediaFiles in %q with %s=%s: %w", ns, field, value, err)
		}
		for i := range list.Items {
			mf := &list.Items[i]
			seen[types.NamespacedName{Namespace: mf.Namespace, Name: mf.Name}] = true
			l.mu.Lock()
			l.observeLocked(FileViewOf(mf, &mf.Status, nil), l.clock.Now())
			l.mu.Unlock()
		}
		return nil
	}
	for _, ns := range namespacesOrAll(in.Namespaces) {
		for _, p := range windowPhases {
			if err := list(ns, catalogv1alpha1.FieldTranscodePhase, string(p)); err != nil {
				return err
			}
		}
		for _, p := range []catalogv1alpha1.GraftPhase{catalogv1alpha1.GraftPhaseQueued, catalogv1alpha1.GraftPhaseRunning} {
			if err := list(ns, catalogv1alpha1.FieldGraftPhase, string(p)); err != nil {
				return err
			}
		}
	}
	if err := l.scanBacklog(ctx, in, seen); err != nil {
		return err
	}
	l.markRebuilt()
	return nil
}

// namespacesOrAll is ns, or the one all-namespaces "" when empty.
func namespacesOrAll(ns []string) []string {
	if len(ns) == 0 {
		return []string{""}
	}
	return ns
}

// scanBacklog is §5.6 step 3: the backlog the window fills from, each open
// video file (mfindex.TranscodeOpen) through in.Eligible, once. The keys
// come from the library's index table with no file decoded, and only the
// open files are read, one at a time, each dropped before the next (the
// ADR-0025 batch, E5): a start costs the files a transcode has not
// settled -- about 1,200 of talos's 19,224 video files, 2026-12-02 -- not
// the library; the window's files, read by the quorum Lists, are not read
// again.
func (l *Ledger) scanBacklog(ctx context.Context, in RebuildInputs, seen map[types.NamespacedName]bool) error {
	if in.Eligible == nil || in.Cache == nil {
		return nil
	}
	for _, ns := range namespacesOrAll(in.Namespaces) {
		opts := []client.ListOption{client.MatchingFields{mfindex.TranscodeOpen: "true"}}
		if ns != "" {
			opts = append(opts, client.InNamespace(ns))
		}
		keys, err := k8s.Keys(ctx, in.Cache, &catalogv1alpha1.MediaFileList{}, opts...)
		if err != nil {
			return fmt.Errorf("admission: rebuild: list the open MediaFiles: %w", err)
		}
		for _, key := range keys {
			if seen[key] {
				continue
			}
			var mf catalogv1alpha1.MediaFile
			if err := in.Cache.Get(ctx, key, &mf, client.UnsafeDisableDeepCopy); err != nil {
				if apierrors.IsNotFound(err) {
					continue // deleted since the keys were read
				}
				return fmt.Errorf("admission: rebuild: read MediaFile %s: %w", key, err)
			}
			e := in.Eligible(ctx, &mf)
			if e == nil {
				continue
			}
			l.mu.Lock()
			l.observeLocked(FileViewOf(&mf, &mf.Status, e), l.clock.Now())
			l.mu.Unlock()
		}
	}
	return nil
}
