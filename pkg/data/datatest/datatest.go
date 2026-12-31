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

// Package datatest serves the manager's data service to a test (ADR-0028):
// the real layer and the real typed services over a client the test owns,
// on an in-memory listener, with a client of them. A test of something
// that calls the data service -- the ui's actions and pages -- runs
// against it, so what it asserts is what the manager's controllers would
// find: the objects the service wrote.
package datatest

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
)

// Options are a served data service's.
type Options struct {
	// Namespace is the namespace an id names an object in.
	Namespace string
	// Now is the service's clock; time.Now when nil.
	Now func() time.Time
	// Origin is what the client says it is (dataclient.Options.Origin).
	Origin string
	// Layer adds to the layer's options (a store, informers).
	Layer func(*data.Options)
	// Guides reads Live TV's rows (pkg/iptv/tables); nil serves none.
	Guides *tables.Reader
	// Recommend is the recommender's buckets (RecommendService.Why); nil
	// serves none.
	Recommend *dataserver.Recommend
	// PlexAccounts is plex.tv on the owner's token
	// (PlexSharingService.SetPlexAvatar); nil serves none.
	PlexAccounts *dataserver.PlexAccounts
	// Artwork keeps uploaded images (ItemService.UploadArtwork); nil keeps
	// none.
	Artwork *dataserver.Artwork
}

// Serve serves the data service over c, the manager's client as the test
// stands for it, until the test ends, and answers a client of it. Every
// API group of c's scheme that is clustarr's is served.
func Serve(t testing.TB, c client.Client, o Options) *dataclient.Client {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	serve(t, c, o, lis)
	dc, err := dataclient.Dial("passthrough:///data", dataclient.Options{
		Origin:      o.Origin,
		DialOptions: []grpc.DialOption{grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) })},
	})
	if err != nil {
		t.Fatalf("datatest: the client: %v", err)
	}
	t.Cleanup(func() { _ = dc.Close() })
	return dc
}

// Listen serves the real layer and services over c, as [Serve] does, on a
// TCP port of the loopback, and returns its address: for a test that
// starts a command which dials the service itself (cmd/ui's
// --data-address). The service asks for no token.
func Listen(t testing.TB, c client.Client, o Options) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("datatest: listen: %v", err)
	}
	serve(t, c, o, lis)
	return lis.Addr().String()
}

// serve runs the layer over c and the services on lis until the test ends.
func serve(t testing.TB, c client.Client, o Options, lis net.Listener) {
	t.Helper()
	lo := data.Options{Client: c}
	seen := map[string]bool{}
	for gvk := range c.Scheme().AllKnownTypes() {
		if strings.HasSuffix(gvk.Group, "clustarr.io") && !seen[gvk.Group] {
			seen[gvk.Group] = true
			lo.Groups = append(lo.Groups, gvk.Group)
		}
	}
	if o.Layer != nil {
		o.Layer(&lo)
	}
	layer, err := data.New(lo)
	if err != nil {
		t.Fatalf("datatest: the layer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = layer.Start(ctx) }()
	served := make(chan error, 1)
	go func() {
		served <- dataserver.Serve(ctx, lis, layer, dataserver.Options{Namespace: o.Namespace, Now: o.Now, Secrets: c, Guides: o.Guides, Recommend: o.Recommend, PlexAccounts: o.PlexAccounts, Artwork: o.Artwork})
	}()
	t.Cleanup(func() {
		cancel()
		_ = <-served
	})
}

// RecommendBuckets are the recommender's buckets on an in-memory bus, empty,
// for Options.Recommend: a test writes into them through the recommender's
// own stores (pkg/recommend/memory, wants, signals) and reads them back
// through RecommendService.Why.
func RecommendBuckets(t testing.TB) *dataserver.Recommend {
	t.Helper()
	bus := membus.New(nil)
	if err := bus.Ensure(context.Background(), events.Default()); err != nil {
		t.Fatalf("datatest: the recommender's buckets: %v", err)
	}
	return &dataserver.Recommend{
		Memory: bus.KV(events.BucketRecommendMemory), Picks: bus.KV(events.BucketRecommend),
		Signals: bus.KV(events.BucketRecommendSignals), Catalog: bus.KV(events.BucketRecommendCatalog),
		Wants: bus.KV(events.BucketRecommendWants), Search: bus,
	}
}
