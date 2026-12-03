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
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// DefaultReapGrace is how long after an item's delete its artwork goes,
	// and how old, by its ModTime, an object must be before a sweep judges
	// it (spec §B.5): the gateway reads an item before fetching its
	// artwork, so a fresh object's item existed moments ago, and the grace
	// covers a fetch in flight at the delete and any read a sweep's list
	// could have raced.
	DefaultReapGrace = 30 * time.Minute

	// reapPageSize bounds one metadata-only List page.
	reapPageSize = 500
)

// The reaper lists each kind's metadata, uncached, to learn which UIDs
// are live; it reads nothing else.
//

// Reaper deletes the artwork of items that no longer exist (spec §B.5):
// every object in events.BucketArtwork whose "<kind>/<uid>" prefix names no
// live item of that kind, once the object is older than Grace. Both
// variants go -- it is the only code that deletes an overlay as well as an
// original -- following grab's reapers (app/grab/engine/torrent.Reaper):
// level-driven, list against list, so it recovers from a deletion nobody
// observed.
//
// It is conservative on every axis where it cannot be sure. A kind whose
// List fails is skipped whole for the sweep -- an empty answer from a failed
// list is not "no live items". A name that is not <kind>/<uid>/..., or a
// kind with no artwork, is left alone. And UIDs, not names, decide: a
// deleted and re-created item has a new UID, so its predecessor's objects
// are orphans even though the name lives on.
//
// One duty joins the delete (artwork design §B.5 as amended 2026-10-07),
// inside the sweep that already lists the whole bucket: it purges the
// orphaned blobs and hollow records of the store (Admin, ADR-0029). Its status audit retired
// with ADR-0019 (A5.2): status.artwork and status.overlay are rendered from
// the objects' metadata by the item keys, which plan a missing,
// metadata-stale or changed object's fetch or render on every pass. It
// never Puts or calls SetMeta.
//
// The delete is the event (the ADR-0025 batch, E7; the architect's
// conditions on C8): a library kind's delete (Album, Book, Audiobook) from
// its change feed, through a follower whose position holds each delete
// through its grace; a custom resource's (Movie, Series, Artist, Author,
// Comic) from its informer, tombstones included, and a start check -- the
// cache's uids of those kinds against the bucket -- for the deletes made
// while no manager ran. The whole sweep runs only at a library follower's
// first start or after it fell behind the feed's trim: never on a clock.
type Reaper struct {
	// Store is Bus.ObjectStore(events.BucketArtwork).
	Store events.ObjectStore

	// Client lists the items for a whole sweep. Production passes
	// mgr.GetAPIReader(): an uncached read of metadata only, once per kind
	// per sweep, so a cache that has not synced cannot make every live
	// item look deleted.
	Client client.Reader
	// Cache, when set, lists the custom resources for the start check (the
	// manager's client, which reads them from its cache); nil is Client.
	Cache client.Reader
	// Informers, when set, deliver the custom resources' deletes.
	Informers cache.Informers
	// Library and Positions, when set, follow the library kinds' deletes
	// from their change feeds; without them the start check covers every
	// kind.
	Library   *library.Store
	Positions libfeed.Positions

	// Grace defaults to DefaultReapGrace.
	Grace time.Duration

	// Clock is the sweep's "now". Nil is the real clock.
	Clock clockwork.Clock

	// Admin purges orphans through the shared events.PurgeOrphans;
	// nil purges none. The manager passes none: its maintenance loop
	// (app/maintenance.ObjectStores) purges every object store of the
	// topology, this bucket included, on this reaper's cadence and grace
	// (ADR-0020 §5).
	Admin events.ObjectStoreAdmin
	// Buckets are purged each sweep; nil is Store's own bucket (the
	// artwork bucket, as Status names it). Only the registration packages
	// name the artwork bucket (TestArtworkWritersAreTheTwoVariantOwners), so
	// the default reads it off the store.
	Buckets []string
}

// NeedLeaderElection makes the reaper a cluster singleton (spec §B.5): the
// bucket is shared, and two sweepers would only race each other's deletes.
func (r *Reaper) NeedLeaderElection() bool { return true }

func (r *Reaper) clock() clockwork.Clock {
	if r.Clock != nil {
		return r.Clock
	}
	return clockwork.NewRealClock()
}

// artworkKinds are the kinds that have artwork. Each is a row of the library
// store when the Reaper has one that holds it (ADR-0024; Movie, Series,
// Artist, Author and Comic since ADR-0030): its deletes come from its change
// feed. A kind the store does not hold is a custom resource, whose deletes
// come from its informer.
var artworkKinds = []commonv1.MediaKind{
	commonv1.MediaKindMovie, commonv1.MediaKindSeries, commonv1.MediaKindArtist,
	commonv1.MediaKindAuthor, commonv1.MediaKindComic,
	commonv1.MediaKindAlbum, commonv1.MediaKindBook, commonv1.MediaKindAudiobook,
}

// kindsByStore splits artworkKinds into the custom resources and the rows.
func (r *Reaper) kindsByStore() (custom, rows []commonv1.MediaKind) {
	for _, kind := range artworkKinds {
		gvk, _ := gvkFor(kind)
		if r.Library != nil && r.Library.Schemas().For(gvk.GroupVersion().WithKind(strings.TrimSuffix(gvk.Kind, "List"))) != nil {
			rows = append(rows, kind)
			continue
		}
		custom = append(custom, kind)
	}
	return custom, rows
}

func (r *Reaper) grace() time.Duration {
	if r.Grace > 0 {
		return r.Grace
	}
	return DefaultReapGrace
}

// Start follows the deletes until ctx is done: the custom resources' from
// their informers, then their start check, and each library kind's from
// its feed. A failed start check is logged and tried again a minute on.
func (r *Reaper) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "catalog.artwork.reaper")
	log := logging.FromContext(ctx)
	customKinds, libraryKinds := r.kindsByStore()
	if r.Informers != nil {
		for _, kind := range customKinds {
			if err := r.watchDeletes(ctx, kind); err != nil {
				return err
			}
		}
	}
	// The library kinds' delete followers start first, on their own: the
	// start check below is the custom resources' (and every kind's only
	// when there is no store), and a check that kept failing held every
	// follower back on talos from rev 340 (the architect, 2026-12-02).
	var wg sync.WaitGroup
	defer wg.Wait()
	if r.Library != nil {
		// Every kind's schema before any follower starts: a Start that
		// returned with followers running would wait on them for a context
		// only the manager's stop, which that return starts, ends.
		schemas := make(map[commonv1.MediaKind]*library.Schema, len(libraryKinds))
		for _, kind := range libraryKinds {
			gvk, _ := gvkFor(kind)
			schemas[kind] = r.Library.Schemas().For(gvk.GroupVersion().WithKind(strings.TrimSuffix(gvk.Kind, "List")))
		}
		for _, kind := range libraryKinds {
			sch := schemas[kind]
			wg.Go(func() {
				_ = libfeed.RunDeletes(ctx, libfeed.DeleteOptions{
					Store: r.Library, Schema: sch, Source: libfeed.DeleteSource("artwork", sch.GVK.Kind), Positions: r.Positions,
					Grace: r.grace(), Clock: r.clock(),
					Handle: func(ctx context.Context, d libfeed.Deleted) error {
						_, err := r.OnDelete(ctx, kind, d.UID)
						return err
					},
					Sweep: func(ctx context.Context) error {
						_, err := r.SweepKinds(ctx, []commonv1.MediaKind{kind}, r.Client)
						return err
					},
				})
			})
		}
	}
	check := customKinds
	reader := r.Cache
	if reader == nil {
		reader = r.Client
	}
	for {
		n, err := r.SweepKinds(ctx, check, reader)
		if err == nil {
			if n > 0 {
				log.Info("artwork: the start check reaped the artwork of items deleted while no manager ran", "deleted", n)
			}
			break
		}
		log.Warn("artwork: the start check was incomplete; trying again", "deleted", n, "err", err)
		select {
		case <-ctx.Done():
			return nil
		case <-r.clock().After(time.Minute):
		}
	}
	<-ctx.Done()
	return nil
}

// watchDeletes hands each delete of a custom resource kind, a tombstone's
// included, to OnDelete once the grace has passed. A restart in the grace
// leaves it to the next start's check.
func (r *Reaper) watchDeletes(ctx context.Context, kind commonv1.MediaKind) error {
	gvk, _ := gvkFor(kind)
	obj := &metav1.PartialObjectMetadata{}
	obj.SetGroupVersionKind(gvk.GroupVersion().WithKind(strings.TrimSuffix(gvk.Kind, "List")))
	inf, err := r.Informers.GetInformer(ctx, obj)
	if err != nil {
		return fmt.Errorf("artwork: the %s informer: %w", kind, err)
	}
	_, err = inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{DeleteFunc: func(o any) {
		if t, ok := o.(toolscache.DeletedFinalStateUnknown); ok {
			o = t.Obj
		}
		m, ok := o.(metav1.Object)
		if !ok || m.GetUID() == "" {
			return
		}
		uid := m.GetUID()
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-r.clock().After(r.grace()):
			}
			if _, err := r.OnDelete(ctx, kind, uid); err != nil && ctx.Err() == nil {
				logging.FromContext(ctx).Warn("artwork: a deleted item's artwork was not reaped; the next start's check will", "kind", string(kind), "err", err)
			}
		}()
	}})
	if err != nil {
		return fmt.Errorf("artwork: the %s delete handler: %w", kind, err)
	}
	return nil
}

// OnDelete deletes every object of the item kind/uid, both variants of
// every image: idempotent, an object already gone is no error.
func (r *Reaper) OnDelete(ctx context.Context, kind commonv1.MediaKind, uid types.UID) (int, error) {
	if uid == "" {
		return 0, nil
	}
	objects, err := r.Store.List(ctx, string(kind)+"/"+string(uid)+"/")
	if err != nil {
		return 0, fmt.Errorf("artwork: list the objects of %s %s: %w", kind, uid, err)
	}
	deleted := 0
	var errs []error
	for _, o := range objects {
		if k, u, ok := parseKey(o.Name); !ok || k != kind || u != uid {
			continue
		}
		if err := r.Store.Delete(ctx, o.Name); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
			errs = append(errs, fmt.Errorf("artwork: delete %s: %w", o.Name, err))
			continue
		}
		deleted++
	}
	return deleted, errors.Join(errs...)
}

// Sweep runs one whole pass over every artwork kind and returns how many
// objects it deleted. Its error joins every List and Delete that failed;
// the pass carries on past each.
func (r *Reaper) Sweep(ctx context.Context) (deleted int, err error) {
	return r.SweepKinds(ctx, artworkKinds, r.Client)
}

// SweepKinds is a pass over the objects of kinds, each kind's live items
// listed through reader.
func (r *Reaper) SweepKinds(ctx context.Context, kinds []commonv1.MediaKind, reader client.Reader) (deleted int, err error) {
	ctx, span := tracing.Start(ctx, "artwork.Reaper.Sweep")
	defer span.End()

	grace := r.grace()
	objects, err := r.Store.List(ctx, "")
	if err != nil {
		tracing.RecordError(span, err)
		return 0, fmt.Errorf("artwork: list the bucket: %w", err)
	}
	now := r.clock().Now()

	var errs []error
	live := map[commonv1.MediaKind]sets.Set[types.UID]{}
	failed := map[commonv1.MediaKind]bool{}
	for _, o := range objects {
		kind, uid, ok := parseKey(o.Name)
		if !ok || !slices.Contains(kinds, kind) {
			continue
		}
		if now.Sub(o.ModTime) < grace || failed[kind] {
			continue
		}
		uids, listed := live[kind]
		if !listed {
			// The cache holds a kind whole and refuses a continue token
			// (talos, 2026-12-02: every start check failed on its second
			// page): a read of it is one list; the apiserver's is paged.
			uids, err = liveUIDs(ctx, reader, kind, r.Cache == nil || reader != r.Cache)
			if err != nil {
				failed[kind] = true
				errs = append(errs, err)
				continue
			}
			live[kind] = uids
		}
		if uids.Has(uid) {
			continue
		}
		if err := r.Store.Delete(ctx, o.Name); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
			errs = append(errs, fmt.Errorf("artwork: delete %s: %w", o.Name, err))
			continue
		}
		deleted++
	}
	countObjects(objects)
	if r.Admin != nil {
		st, err := r.Store.Status(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("artwork: the bucket's status: %w", err))
		}
		errs = append(errs, r.purge(ctx, st.Bucket, grace)...)
	}
	err = errors.Join(errs...)
	if err != nil {
		tracing.RecordError(span, err)
	}
	return deleted, err
}

// purge runs the shared orphan purge (events.PurgeOrphans) over Buckets
// with the reaper's grace, which covers a Put in progress (its blob
// precedes its record). own is Store's bucket, "" when its status could not be
// read. A bucket this deployment never created is skipped.
func (r *Reaper) purge(ctx context.Context, own string, grace time.Duration) []error {
	if r.Admin == nil {
		return nil
	}
	buckets := r.Buckets
	if len(buckets) == 0 && own != "" {
		buckets = []string{own}
	}
	purged, err := events.PurgeOrphans(ctx, r.Admin, buckets, grace)
	for _, p := range purged {
		if p.Blobs > 0 || p.Records > 0 {
			logging.FromContext(ctx).Info("artwork: purged orphans", "bucket", p.Bucket,
				"blobs", p.Blobs, "bytes", p.Bytes, "records", p.Records)
		}
	}
	if err != nil {
		return []error{fmt.Errorf("artwork: %w", err)}
	}
	return nil
}

// parseKey reads "<kind>/<uid>/..." back out of an ArtworkKey, reporting
// false for a name of any other shape or a kind with no artwork.
func parseKey(name string) (commonv1.MediaKind, types.UID, bool) {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) < 3 || parts[1] == "" {
		return "", "", false
	}
	kind := commonv1.MediaKind(parts[0])
	if _, ok := gvkFor(kind); !ok {
		return "", "", false
	}
	return kind, types.UID(parts[1]), true
}

// liveUIDs lists every item of kind in every namespace, metadata only, in
// pages when paged (the apiserver), else in one list (a cache, which holds
// the kind whole and refuses the continue token it hands out).
func liveUIDs(ctx context.Context, reader client.Reader, kind commonv1.MediaKind, paged bool) (sets.Set[types.UID], error) {
	gvk, _ := gvkFor(kind)
	uids := sets.New[types.UID]()
	cont := ""
	for {
		list := &metav1.PartialObjectMetadataList{}
		list.SetGroupVersionKind(gvk)
		var opts []client.ListOption
		if paged {
			opts = append(opts, client.Limit(reapPageSize))
		}
		if cont != "" {
			opts = append(opts, client.Continue(cont))
		}
		if err := reader.List(ctx, list, opts...); err != nil {
			return nil, fmt.Errorf("artwork: list %s: %w", kind, err)
		}
		for i := range list.Items {
			uids.Insert(list.Items[i].UID)
		}
		// A cache's list is the whole kind, and still carries a continue
		// token ("continue-not-supported", on every list it serves) that
		// it refuses back: one list is all of it.
		cont = list.Continue
		if !paged || cont == "" {
			return uids, nil
		}
	}
}

// metaVersionNone labels ArtworkObjects for an object stored before object
// metadata existed.
const metaVersionNone = "none"

// countObjects sets ArtworkObjects from a bucket listing: the backfill's
// progress, by variant and metadata version.
func countObjects(objects []events.ObjectInfo) {
	counts := map[[2]string]int{}
	for _, o := range objects {
		variant := o.Name[strings.LastIndex(o.Name, "/")+1:]
		if !events.KnownArtworkVariant(variant) {
			continue
		}
		v := o.Metadata[events.ArtworkMetaKeyVersion]
		if v == "" {
			v = metaVersionNone
		}
		counts[[2]string{variant, v}]++
	}
	metrics.ArtworkObjects.Reset()
	for k, n := range counts {
		metrics.ArtworkObjects.WithLabelValues(k[0], k[1]).Set(float64(n))
	}
}
