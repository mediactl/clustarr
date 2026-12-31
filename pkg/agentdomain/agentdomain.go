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

// Package agentdomain is the table of agent domains (spec 2026-10-06
// §9.1.1, §9.2): which durable consumers each domain drains, whether the
// manager's HPA reconciler autoscales it and from what floor, which other
// topology consumers live elsewhere (Fixed), and which consumers keep
// MaxAckPending at one pod's slots because a limiter downstream bounds
// them (Throttled). The autoscale reconciler, the External Metrics API, the
// agent's domain wiring and the guards all read it. It imports only
// pkg/events.
package agentdomain

import "github.com/mediactl/clustarr/pkg/events"

// The autoscaling contract between the installers and the manager
// (§10.2.2).
const (
	// LabelDomain marks an autoscaled Deployment with its domain; the
	// reconciler selects Deployments by it.
	LabelDomain = "autoscale.clustarr.io/domain"
	// AnnotationPaused "true" deletes the domain's HPA and leaves its
	// replicas alone: the supported way to pause an agent.
	AnnotationPaused = "autoscale.clustarr.io/paused"
	// AnnotationMinReplicas raises the HPA's minReplicas above the
	// domain's floor.
	AnnotationMinReplicas = "autoscale.clustarr.io/min-replicas"
	// MetricConsumerLag is the one external metric: NumPending +
	// NumAckPending of a durable, labelled stream and consumer.
	MetricConsumerLag = "clustarr_consumer_lag"
)

// Domain names: `agent --domain <name>`, and markers, its own binary.
const (
	Catalog       = "catalog"
	Events        = "events"
	Metadata      = "metadata"
	Import        = "import"
	Index         = "index"
	Caption       = "caption"
	TorrentEngine = "torrent-engine"
	UsenetEngine  = "usenet-engine"
	DirectEngine  = "direct-engine"
	Trailers      = "trailers"
	Recommend     = "recommend"
	Markers       = "markers"
)

// Domain is one row of the table.
type Domain struct {
	// Name is the --domain value and the LabelDomain value.
	Name string
	// Autoscaled is true when the manager owns an HPA for the domain's
	// Deployment; false means fixed replicas.
	Autoscaled bool
	// MinReplicas is the HPA floor; AnnotationMinReplicas may raise it.
	MinReplicas int32
	// Consumers are the static durables the domain drains.
	Consumers []string
	// Serves are the RPC verbs the domain's responders answer: a request to
	// one that finds no responder means no agent of the domain is up, which
	// the manager's dispatch reads as the domain's NoAgent (ADR-0020 §4).
	Serves []string
	// PerNode scales the domain one pod per node rather than one per a
	// pod's slots of work: its HPA targets an AverageValue of 1 on each
	// durable's lag, so a backlog of at least as many tasks as matching
	// nodes runs a pod on every one, a smaller one that many pods, and none
	// none; maxReplicas is the matching nodes. For work bound by a node's
	// own resources (markers: its CPUs and its reads from /data), where a
	// second pod on a node only splits them. Its durables' MaxAckPending
	// feeds every node at PerNodeSlotsCeiling slots
	// (TestPerNodeDurablesFeedEveryNode), and its installers spread its pods
	// by hostname with DoNotSchedule (test/guards).
	PerNode bool
}

// AutoSlots reports whether consumer's per-pod slots in d are each pod's
// own, sized from the CPUs it can use (events.SlotsForCPUs): d scales per
// node, whose nodes need not match, and overrides (CLUSTARR_CONSUMER_SLOTS)
// names no slots for consumer. An override always wins. The autoscaler,
// which cannot see a pod's CPUs, feeds such a consumer at
// events.PerNodeSlotsCeiling a pod.
func (d Domain) AutoSlots(consumer string, overrides map[string]int) bool {
	_, set := overrides[consumer]
	return d.PerNode && !set
}

// PodSlots is c's per-pod slots in a pod of d that can use cpus CPUs: an
// override; else, where AutoSlots, one per coresPerSlot of the cpus within
// [1, events.PerNodeSlotsCeiling]; else c.Slots. It is what the pod runs and
// reports in its presence record.
func (d Domain) PodSlots(c events.ConsumerSpec, overrides map[string]int, cpus, coresPerSlot int) int {
	if d.AutoSlots(c.Name, overrides) {
		return events.SlotsForCPUs(cpus, coresPerSlot)
	}
	return events.SlotsFor(c, overrides)
}

// Domains is every agent domain and markers, in §3.5.3's order. A fresh
// slice on every call.
func Domains() []Domain {
	return []Domain{
		// The grab worker retired (ADR-0019 A4.4): every grab is the owner
		// key's in the manager. catalog stays at one (owner, 2026-11-10):
		// from zero, the searches the pace spread out while a pod started
		// reached the indexers at once, and a person's "Search now" waited
		// for the pod; it cold-started 20 times in 30 hours on talos.
		{Name: Catalog, Autoscaled: true, MinReplicas: 1, Consumers: []string{
			events.ConsumerCatalogSearchHigh, events.ConsumerCatalogSearchNorm,
			events.ConsumerCatalogArtworkRender,
		}},
		// events stays at one or more: its Limits streams are memory with
		// discard-old on single-node NATS (§3.5.4, OD30). The history sink
		// and the DLQ projector moved into the manager (ADR-0019 §7.7), and
		// the redownload consumer retired (A4.4).
		{Name: Events, Autoscaled: true, MinReplicas: 1, Consumers: []string{
			events.ConsumerCatalogRSSMatcher,
		}},
		// One replica: RPC responders and in-process provider limiters
		// (ADR-0007).
		{Name: Metadata, Consumers: []string{
			events.ConsumerCatalogMetadata, events.ConsumerCatalogArtworkFetch,
			events.ConsumerCatalogMarkers, events.ConsumerCatalogImageSet,
		}, Serves: []string{
			events.RPCMetadataLookup, events.RPCMetadataSearch, events.RPCMetadataResolve,
			events.RPCMetadataExtras, events.RPCMetadataTrailers,
		}},
		// The R3 probe queue's two lanes ride with the import consumers: a
		// ProbeVersion raise's backlog scales the import domain out.
		// One replica always runs: the watch of the import lists
		// (app/import/worker/importlist.Worker.Watch) asks Plex every few
		// seconds, which no consumer's lag wakes a pod for.
		{Name: Import, Autoscaled: true, MinReplicas: 1, Consumers: []string{
			events.ConsumerImportScan, events.ConsumerImportFile, events.ConsumerImportList,
			events.ConsumerImportRecycle, events.ConsumerImportNFO,
			events.ConsumerImportProbeHigh, events.ConsumerImportProbeLow,
		}},
		// One replica: the release index, the RPC responders, the facade
		// and the per-host limiter (OD15).
		{Name: Index, Consumers: []string{events.ConsumerIndexRSS}, Serves: []string{
			events.RPCIndexSearch, events.RPCIndexDownload, events.RPCIndexQuery, events.RPCIndexBlocklist,
		}},
		{Name: Caption, Autoscaled: true, Consumers: []string{
			events.ConsumerCaptionFetchHigh, events.ConsumerCaptionFetchNormal,
		}},
		// Rendered per DownloadClient by the manager; no durables.
		{Name: TorrentEngine},
		{Name: UsenetEngine},
		{Name: DirectEngine},
		// One replica, optional (ADR-0023): its one handler is the
		// clustarr-trailers bucket's only writer.
		{Name: Trailers, Consumers: []string{events.ConsumerTrailers}},
		// One replica: the model ranks one person at a time.
		{Name: Recommend, Consumers: []string{events.ConsumerRecommend, events.ConsumerRecommendSettle, events.ConsumerRecommendTrain}},
		// A pod per node: an analysis is bound by its node's CPUs and its
		// reads from /data, so two pods on a node only split them.
		{Name: Markers, Autoscaled: true, PerNode: true, Consumers: []string{events.ConsumerMarkersAnalyze}},
	}
}

// ServedBy is the domain whose responders answer the RPC verb subject
// (Domain.Serves), false for a subject no domain serves.
func ServedBy(subject string) (string, bool) {
	for _, d := range Domains() {
		for _, v := range d.Serves {
			if v == subject {
				return d.Name, true
			}
		}
	}
	return "", false
}

// Lookup returns the named domain.
func Lookup(name string) (Domain, bool) {
	for _, d := range Domains() {
		if d.Name == name {
			return d, true
		}
	}
	return Domain{}, false
}

// Fixed is every other static topology consumer, with why it is homed
// outside the agent domains. The transcode pools' durables are dynamic
// (events.TranscodeTaskConsumerName) and are not in events.Default().
func Fixed() map[string]string {
	return map[string]string{
		events.ConsumerCatalogSegmentsPlan: "manager: the segment planner reads the manager's Episode and MediaFile indexes (app/catalog/segmentplan, registered by app/catalog/manager)",
		events.ConsumerIntakeCandidate:     "manager: the leader-only candidate inbox, acked after the owner's pass decides (app/intake, ADR-0019 §8.4)",
		events.ConsumerIntakeScan:          "manager: the leader-only scan intake, acked after the scan applier writes (app/intake, ADR-0019 §8.4)",
		events.ConsumerTaskEvents:          "manager: the leader-only advisory intake, nak and term advisories to delivery state (app/intake/advisory, ADR-0019 §8.2)",
		events.ConsumerCatalogHistory:      "manager: the leader-only history sink, domain events to Kubernetes Events (app/catalog/worker/history, ADR-0019 §7.7)",
		events.ConsumerNotifyLibrary:       "manager: the leader-only notifier, library events matching a rule to a webhook (app/notify)",
		events.ConsumerDLQProjector:        "manager: the leader-only DLQ projector, shared with the advisory intake's second net (app/catalog/worker/history, ADR-0019 §8.5)",
	}
}

// Throttled is every autoscaled consumer whose throughput a limiter
// downstream sets, mapped to that limiter. Its MaxAckPending stays at one
// pod's slots, so its domain's HPA scales 0..1 (§9.1.1, OD46): more
// replicas would add pods the limiter cannot feed, and for search would
// turn queued work into paced skips that cost an item its live search.
func Throttled() map[string]string {
	const indexLimiter = "index's per-host limiter in the one index agent (app/indexer/search/fanout.go): every query waits its requestDelay inside a 45 s budget"
	const provider = "the shared subtitle-provider token bucket (app/caption/throttle, KV clustarr-provider-throttle)"
	return map[string]string{
		events.ConsumerCatalogSearchHigh:  indexLimiter,
		events.ConsumerCatalogSearchNorm:  indexLimiter,
		events.ConsumerCaptionFetchHigh:   provider,
		events.ConsumerCaptionFetchNormal: provider,
	}
}
