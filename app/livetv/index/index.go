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

// Package index is the IPTVChannel field index both Live TV controllers
// find a provider's channels by (spec 2026-10-07 §5.1): a namespace List per
// event would scale as watched × listed, the gotcha the startup map
// functions hit.
package index

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/names"
)

// ChannelByProvider is the field index an IPTVChannel is found under by its
// spec.providerRef.
const ChannelByProvider = "livetv.spec.providerRef"

// Extract is the [ChannelByProvider] indexer.
func Extract(o client.Object) []string {
	ch, ok := o.(*clustarrv1.IPTVChannel)
	if !ok || ch.Spec.ProviderRef == "" {
		return nil
	}
	return []string{ch.Spec.ProviderRef}
}

// ChannelsOf lists the IPTVChannels of provider in namespace through
// [ChannelByProvider], in name order: the cache's index answers in no
// order, so a configuration built from the list read as changed on every
// reconcile and the tuner rendered the guide each time (talos, 2026-11-03:
// a 3.7 GB render every ten minutes, nothing changed).
func ChannelsOf(ctx context.Context, c client.Reader, namespace, provider string) ([]clustarrv1.IPTVChannel, error) {
	var list clustarrv1.IPTVChannelList
	if err := c.List(ctx, &list, client.InNamespace(namespace), client.MatchingFields{ChannelByProvider: provider}); err != nil {
		return nil, fmt.Errorf("livetv index: list IPTVChannels of %s/%s: %w", namespace, provider, err)
	}
	slices.SortFunc(list.Items, func(a, b clustarrv1.IPTVChannel) int { return strings.Compare(a.Name, b.Name) })
	return list.Items, nil
}

// ChannelsByKey indexes a provider's channels by spec.key, one channel a
// key. Two channels of one key (one made by hand under another name, or a
// timeshift copy) are one too many: the one named by names.ChannelObjectName
// -- the lineup's and the ui's name for the key -- stands, else the first by
// name, whatever order channels come in. The lineup controller applies its
// plan to the chosen channel and deactivates the others; the provider
// controller checks the plan against the same choice, so the two never
// disagree on which channel carries a key. The pointers are into channels.
func ChannelsByKey(provider string, channels []clustarrv1.IPTVChannel) map[string]*clustarrv1.IPTVChannel {
	canonical := func(ch *clustarrv1.IPTVChannel) bool {
		return ch.Name == names.ChannelObjectName(provider, ch.Spec.Key)
	}
	out := make(map[string]*clustarrv1.IPTVChannel, len(channels))
	for i := range channels {
		ch := &channels[i]
		prev, ok := out[ch.Spec.Key]
		switch {
		case !ok:
		case canonical(prev):
			continue
		case !canonical(ch) && prev.Name <= ch.Name:
			continue
		}
		out[ch.Spec.Key] = ch
	}
	return out
}

var (
	mu         sync.Mutex
	registered = map[client.FieldIndexer]bool{}
)

// Register adds [ChannelByProvider] to mgr's cache once. Both controllers
// call it from SetupWithManager: a second IndexField for one (type, field)
// on one cache is an "indexer conflict" at start, so a repeat is a no-op.
func Register(ctx context.Context, mgr ctrl.Manager) error {
	mu.Lock()
	defer mu.Unlock()
	idx := mgr.GetFieldIndexer()
	if registered[idx] {
		return nil
	}
	if err := idx.IndexField(ctx, &clustarrv1.IPTVChannel{}, ChannelByProvider, Extract); err != nil {
		return fmt.Errorf("livetv index: index IPTVChannel by provider: %w", err)
	}
	registered[idx] = true
	return nil
}

// FilterRules are spec.filters as the tuner and the lineup controller read
// a playlist through them: one conversion, so the candidates the lineup is
// planned from are the candidates the tuner renders.
func FilterRules(p *clustarrv1.IPTVProvider) []filter.Rule {
	var out []filter.Rule
	for _, f := range p.Spec.Filters {
		out = append(out, filter.Rule{
			Name: f.Name, Type: string(f.Type), Match: f.Match, Include: f.Include,
			Exclude: f.Exclude, CaseSensitive: f.CaseSensitive, Enabled: f.EnabledOrDefault(),
		})
	}
	return out
}
