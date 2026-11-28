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

package transcode

import (
	"context"

	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/k8s/rowcache"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/records/recordsource"
)

// Sources: S12 (a TranscodeProfile's create, delete or generation: every
// movie and episode file, at low priority, loop spec §3.3, §3.11; only files
// whose block changes are written, through the status-write limiter) and
// S22 (admission's grants, directives and changed wait reasons, at
// admission.GrantPriority) and S17 (clustarr-transcodes' answers).
func (a *Adapter) Sources(mgr ctrl.Manager) ([]remediation.Source, error) {
	// The cache itself, not the client over it: the fan-out reads keys
	// through rowcache.Keys, which the cache answers without decoding.
	c := mgr.GetCache()
	low := func(ctx context.Context, q workqueue.TypedRateLimitingInterface[remediation.Key]) {
		videoFilesLow(ctx, c, q)
	}
	var srcs []remediation.Source
	if a.o.LoopSource != nil {
		srcs = append(srcs, remediation.Source{Name: "S22/admission", Raw: a.o.LoopSource})
	}
	if a.o.Bus != nil {
		// S17: a worker's claim or answer in clustarr-transcodes (§4.9).
		srcs = append(srcs, remediation.Source{
			Name: "S17/clustarr-transcodes", Raw: recordsource.New(a.o.Bus, events.BucketTranscodes, remediation.FileKey),
		})
	}
	return append(srcs, []remediation.Source{
		{
			Name: "S12/TranscodeProfile", Object: &transcodev1alpha1.TranscodeProfile{},
			Handler: remediation.Pure(handler.TypedFuncs[client.Object, remediation.Key]{
				CreateFunc: func(ctx context.Context, _ event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
					low(ctx, q)
				},
				UpdateFunc: func(ctx context.Context, _ event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
					low(ctx, q)
				},
				DeleteFunc: func(ctx context.Context, _ event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[remediation.Key]) {
					low(ctx, q)
				},
			}),
			Predicates: []predicate.Predicate{k8s.GenerationChanged()},
		},
	}...), nil
}

// videoFilesLow enqueues every movie and episode file at handler.LowPriority,
// by key through the MediaKind index: no file is decoded (2026-11-03: each
// TranscodeProfile's event at the manager's start decoded all 14,600).
func videoFilesLow(ctx context.Context, c client.Reader, q workqueue.TypedRateLimitingInterface[remediation.Key]) {
	var keys []remediation.Key
	for _, kind := range transcodeplan.EligibleKinds() {
		nns, err := rowcache.Keys(ctx, c, &catalogv1alpha1.MediaFileList{}, client.MatchingFields{mfindex.MediaKind: string(kind)})
		if err != nil {
			logging.FromContext(ctx).Error("transcode: list MediaFiles for a TranscodeProfile change", "kind", kind, "err", err)
			return
		}
		for _, nn := range nns {
			keys = append(keys, remediation.Key{Kind: remediation.KindMediaFile, Namespace: nn.Namespace, Name: nn.Name})
		}
	}
	if pq, ok := q.(priorityqueue.PriorityQueue[remediation.Key]); ok {
		pq.AddWithOpts(priorityqueue.AddOpts{Priority: new(handler.LowPriority)}, keys...)
		return
	}
	for _, k := range keys {
		q.Add(k)
	}
}
