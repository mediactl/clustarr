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

package metrics

// durationBucketsLongMax is the minimum acceptable top boundary for
// durationBucketsLong, in seconds (3 days). Guarded by
// TestDurationBucketsLongCoverDaysNotHours in metrics_test.go so the
// ceiling cannot silently regress back to a few hours.
const durationBucketsLongMax = 259200

// Bucket sets shared by histograms whose observations land far outside
// prometheus.DefBuckets' 5ms-10s range. Each is documented at its use site
// below; they live here so the same boundaries are visible in one place.
var (
	// durationBucketsLong covers operations that run from a few seconds to
	// several days: downloads (a starved torrent can sit for days) and
	// transcodes (a large remux on a loaded CPU tier can run most of a
	// day). The top boundary must stay at or above durationBucketsLongMax
	// (3 days) or histogram_quantile silently clamps a slow/stuck tail to
	// the last finite bucket instead of reporting it — precisely the
	// failure mode the download_duration_seconds and
	// transcode_duration_seconds rows in docs/observability.md warn about.
	durationBucketsLong = []float64{
		1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600, 7200, 14400, 28800,
		43200, 86400, 172800, 259200,
	}

	// durationBucketsShort covers sub-second to roughly a minute: indexer
	// queries and work-queue handlers, which are expected to be fast and
	// where a slow tail matters at fine granularity.
	durationBucketsShort = []float64{
		.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60,
	}

	// countBuckets covers small non-negative counts, such as how many
	// releases a single indexer query returned.
	countBuckets = []float64{0, 1, 2, 5, 10, 20, 50, 100, 200, 500}

	// ratioBuckets covers a 0-1.5 fraction, such as transcoded output size
	// relative to input size.
	ratioBuckets = []float64{
		0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1.0, 1.2, 1.5,
	}
)

// Download telemetry, used by grab.
var (
	// DownloadBytesTotal counts bytes downloaded, by protocol and client.
	DownloadBytesTotal = newCounterVec(
		"clustarr_download_bytes_total",
		"Total bytes downloaded, by protocol and client.",
		"protocol", "client",
	)

	// DownloadSpeedBytes is the current download speed in bytes per
	// second, by protocol and client.
	DownloadSpeedBytes = newGaugeVec(
		"clustarr_download_speed_bytes_per_second",
		"Current download speed in bytes per second, by protocol and client.",
		"protocol", "client",
	)

	// DownloadsActive is the number of downloads currently in progress, by
	// protocol and client.
	DownloadsActive = newGaugeVec(
		"clustarr_downloads_active",
		"Number of downloads currently active, by protocol and client.",
		"protocol", "client",
	)

	// DownloadDuration is how long a download takes from start to a
	// terminal outcome, by protocol and outcome.
	DownloadDuration = newHistogramVec(
		"clustarr_download_duration_seconds",
		"Duration of downloads in seconds, by protocol and outcome.",
		durationBucketsLong,
		"protocol", "outcome",
	)

	// DownloadsCompleted counts downloads that reached a terminal state,
	// by protocol and outcome.
	DownloadsCompleted = newCounterVec(
		"clustarr_downloads_completed_total",
		"Total downloads completed, by protocol and outcome.",
		"protocol", "outcome",
	)
)

// Usenet engine fleet telemetry (spec 2026-11-27 §5.3), recorded by each
// usenet engine. The labels are the DownloadClient and the engine
// ("<client>-<ordinal>"): operator-named objects, a handful of each.
var (
	// UsenetConnectionsHeld is the provider connections an engine's
	// transfers hold in the shared ledger.
	UsenetConnectionsHeld = newGaugeVec(
		"clustarr_usenet_connections_held",
		"Provider connections the usenet engine's transfers hold in the shared ledger, by client and engine.",
		"client", "engine",
	)

	// UsenetEngineBudget is the download rate an engine holds itself to,
	// in bits per second; 0 with no budget.
	UsenetEngineBudget = newGaugeVec(
		"clustarr_usenet_engine_budget_bits_per_second",
		"Bandwidth budget the usenet engine holds itself to in bits per second (0: none), by client and engine.",
		"client", "engine",
	)
)

// Import telemetry, used by import.
var (
	// ImportFilesTotal counts files that entered the library, by kind
	// (movie, episode, track, ...), mode (hardlink, copy, move) and
	// outcome.
	ImportFilesTotal = newCounterVec(
		"clustarr_import_files_total",
		"Total files imported into the library, by kind, mode and outcome.",
		"kind", "mode", "outcome",
	)

	// ImportUnmatchedTotal counts files the scanner could not attribute to
	// any resource, by kind and reason. This is the manual-work signal:
	// LibraryScan.status.unmatched entries, aggregated.
	ImportUnmatchedTotal = newCounterVec(
		"clustarr_import_unmatched_total",
		"Total scanner guesses that failed, by kind and reason.",
		"kind", "reason",
	)
)

// Indexer telemetry, used by index.
var (
	// IndexerQueryDuration is how long an indexer query takes, by indexer
	// and function (search, caps, ...). A search mode's or an RSS page's is
	// the request alone, from the moment its turn came (IndexerQueryWait
	// is the time before; owner, 2026-11-10: the two had been one number,
	// and a 2 s requestDelay queue read as a slow indexer).
	IndexerQueryDuration = newHistogramVec(
		"clustarr_indexer_query_duration_seconds",
		"Duration of indexer queries in seconds, by indexer and function; a search's or an RSS page's from the moment it was sent.",
		durationBucketsShort,
		"indexer", "function",
	)

	// IndexerQueryWait is how long a search mode's query or an RSS page
	// waited before it was sent, by indexer and function: for its client,
	// its place in the query window and its turn on the indexer's rate
	// limiter (spec.requestDelay). A query whose turn never came within its
	// search's budget (a paced skip) is observed too, at the time it gave up.
	IndexerQueryWait = newHistogramVec(
		"clustarr_indexer_query_wait_seconds",
		"Time indexer queries waited for their turn (spec.requestDelay, the query window) before they were sent, by indexer and function.",
		durationBucketsShort,
		"indexer", "function",
	)

	// IndexerQueriesTotal counts indexer queries, by indexer and outcome
	// (ok, error, rate_limited, banned, ...).
	IndexerQueriesTotal = newCounterVec(
		"clustarr_indexer_queries_total",
		"Total indexer queries, by indexer and outcome.",
		"indexer", "outcome",
	)

	// IndexerReleasesReturned is the distribution of how many releases a
	// single query returned, by indexer.
	IndexerReleasesReturned = newHistogramVec(
		"clustarr_indexer_releases_returned",
		"Number of releases returned per indexer query, by indexer.",
		countBuckets,
		"indexer",
	)

	// IndexerReleasesDropped counts releases the local index refused, by
	// indexer. An RSS poll drops them rather than failing the whole page --
	// relindex validates a batch before it opens its transaction, so one
	// malformed row would otherwise lose every good release beside it -- and
	// this is the only signal that it happened.
	//
	// There is deliberately no reason label: the reasons are few but the
	// operator question is "is this indexer sending me garbage", which the
	// rate alone answers, and the log line carries the reason per row.
	IndexerReleasesDropped = newCounterVec(
		"clustarr_indexer_releases_dropped_total",
		"Total releases dropped because the local index would refuse them, by indexer.",
		"indexer",
	)
)

// Search telemetry, used by catalog's release decision pipeline.
var (
	// ReleaseParsesTotal counts release.Parse calls by how each was
	// answered: from the parse cache (cached), read (parsed), read after a
	// read that timed out (parsed_after_timeout), or timed out on every try
	// (timeout). cached over the whole is the cache's hit ratio; the
	// timeouts are what a CPU limit costs, for regexp2's 50 ms budget is
	// wall clock.
	ReleaseParsesTotal = newCounterVec(
		"clustarr_release_parses_total",
		"release.Parse calls by how each was answered: cached, parsed, parsed_after_timeout or timeout.",
		"result",
	)
	// SearchDecisionsTotal counts release accept/reject decisions, by kind,
	// decision and reason. This is the metric behind the most common
	// support question: why was this release rejected.
	SearchDecisionsTotal = newCounterVec(
		"clustarr_search_decisions_total",
		"Total release search decisions, by kind, decision and reason.",
		"kind", "decision", "reason",
	)

	// SeasonSearchesTotal counts the seasons of a person's series or season
	// search, or of the automatic season search, that reached a final phase
	// (Wave S), by trigger (series, season, interactive, automatic; and
	// since 2026-11-10 volume, a comic's planned volume search, the one
	// season that is the whole volume, design D10) and outcome (answered,
	// skipped, failed, timedOut, paced, canceled). No label names a series
	// or a comic.
	SeasonSearchesTotal = newCounterVec(
		"clustarr_season_searches_total",
		"Season searches that reached a final phase, by trigger and outcome.",
		"trigger", "outcome",
	)

	// SearchResultsTotal counts the interactive search results the Search
	// controller incorporated (Wave S), by band: approved, rejected,
	// otherTitles. No label names a release or a title.
	SearchResultsTotal = newCounterVec(
		"clustarr_search_results_total",
		"Interactive search results incorporated, by band.",
		"band",
	)

	// MetadataCacheHitsTotal counts metadata gateway cache lookups. The tier
	// is the whole cardinality budget: never label this by title or id.
	MetadataCacheHitsTotal = newCounterVec(
		"clustarr_metadata_cache_hits_total",
		"Total metadata cache lookups, by tier and outcome.",
		"tier", "outcome",
	)
)

// Transcode telemetry, used by transcode.
var (
	// TranscodesActive is the number of transcodes currently
	// running, by tier (cpu, gpu).
	TranscodesActive = newGaugeVec(
		"clustarr_transcode_jobs_active",
		"Number of transcode jobs currently active, by tier.",
		"tier",
	)

	// TranscodeDuration is how long a transcode takes, by tier, resolution
	// and outcome.
	TranscodeDuration = newHistogramVec(
		"clustarr_transcode_duration_seconds",
		"Duration of transcodes in seconds, by tier, resolution and outcome.",
		durationBucketsLong,
		"tier", "resolution", "outcome",
	)

	// TranscodeSpeedRatio is encode speed relative to real time (1.0 = real
	// time, 2.0 = twice as fast as playback), by tier.
	TranscodeSpeedRatio = newGaugeVec(
		"clustarr_transcode_speed_ratio",
		"Encode speed relative to real time (1.0 = real time), by tier.",
		"tier",
	)

	// TranscodeSizeRatio is output size relative to input size, by tier and
	// resolution — the space actually saved, the point of the service.
	TranscodeSizeRatio = newHistogramVec(
		"clustarr_transcode_size_ratio",
		"Output size relative to input size, by tier and resolution.",
		ratioBuckets,
		"tier", "resolution",
	)

	// TranscodeBacklogFiles is each profile's backlog beyond the window
	// (loop spec §5.16): eligible files admission holds in memory and has
	// not planned yet. The profile is bounded configuration, not a title.
	TranscodeBacklogFiles = newGaugeVec(
		"clustarr_transcode_backlog_files",
		"Files eligible for a profile's window that admission holds in memory.",
		"profile",
	)

	// TranscodeLedgerCorrections counts resync corrections: an observation
	// the admission ledger missed (loop spec §5.6).
	TranscodeLedgerCorrections = newCounterVec(
		"clustarr_transcode_ledger_corrections_total",
		"Admission ledger entries a resync's quorum read corrected.",
	)

	// LiveTVPlansRefusedTotal counts the plans the Live TV executor did not
	// apply (app/livetv/executor), once per plan: its Secret could not be
	// read (secret), it is of a version this build does not read (version),
	// or it does not decode (decode).
	LiveTVPlansRefusedTotal = newCounterVec(
		"clustarr_livetv_plans_refused_total",
		"Provider plans the Live TV executor did not apply, by reason; it keeps serving what it had.",
		"reason",
	)

	// LiveTVPlanBytes is the size of each provider's plan record as last
	// written, of the 768 KiB a record may be (tunerconfig.MaxPlanValue): a
	// plan over it is refused whole.
	LiveTVPlanBytes = newGaugeVec(
		"clustarr_livetv_plan_bytes",
		"Bytes of each IPTVProvider's plan record as the provider controller last wrote it.",
		"provider",
	)
	// LiveTVStatusChannelsUnreported is how many channels the executor left
	// out of a provider's status record to fit its value; 0 for none.
	LiveTVStatusChannelsUnreported = newGaugeVec(
		"clustarr_livetv_status_channels_unreported",
		"Channels the Live TV executor left out of a provider's status record to fit it; their status stays as it was.",
		"provider",
	)

	// LibraryListMemoTotal counts a pass's lists of a library kind by how
	// each was answered (pkg/library, WithListMemo): read from the store, or
	// from the pass's first read of the same list (memo).
	LibraryListMemoTotal = newCounterVec(
		"clustarr_library_list_memo_total",
		"Lists of a library kind made within a remediation pass, by kind and whether the store was read or the pass's first read answered.",
		"kind", "result",
	)
	// LibraryListRows counts the rows the library database returned to a
	// list of a kind or to a watch's initial events (ADR-0024): what a
	// reader of the store pulled, whatever it then kept. A kind's rate far
	// above its row count over the same time is a caller listing the whole
	// kind on a timer, as the transcode ledger did (2026-11-26).
	LibraryListRows = newCounterVec(
		"clustarr_library_list_rows_total",
		"Rows the library database returned to lists and initial watch events, by kind.",
		"kind",
	)
	// The ownership observer (pkg/library/ownership/observe): beside every
	// write the store makes with server-side apply, what the ownership table
	// would have made of it. A violation is a write outside its writer's
	// share; a divergence is a write whose result differs from server-side
	// apply's; checked is every write, so a share that never wrote is seen.
	// They change nothing that is written.
	LibraryOwnershipViolations = newCounterVec("clustarr_library_ownership_violations_total",
		"Library writes that static ownership would refuse, by kind, manager and subresource (main or status).", "kind", "manager", "subresource")
	LibraryOwnershipDivergences = newCounterVec("clustarr_library_ownership_divergences_total",
		"Library writes whose result under static ownership differs from server-side apply's, by kind, manager and subresource.", "kind", "manager", "subresource")
	LibraryOwnershipChecked = newCounterVec("clustarr_library_ownership_checked_total",
		"Library writes the ownership observer checked, by kind, manager and subresource.", "kind", "manager", "subresource")
	// LibraryIndexLag is how long the leader's indexer has been behind its
	// kind's feed (the ADR-0025 batch, B2): 0 while it is at the head.
	LibraryIndexLag = newGaugeVec("clustarr_library_index_lag_seconds",
		"How long the library indexer has been behind the kind's change feed, by kind; 0 at the head.", "kind")
	// LibraryIndexRowsWritten counts the objects whose index rows the
	// indexer wrote (each object's rows replaced whole), by kind.
	// LibraryFeedCatchups counts a consumer's catch-ups of a kind's feed by
	// version (the ADR-0025 batch, A1-2): cause "start" for a start's,
	// "expired" for a cursor found behind the trim. Never skipped silently.
	// LibraryProjectionBytes is what a feed source holds of its kind's
	// objects (E1): 8 bytes a projection's hash per object and the kept
	// projections' values.
	LibraryProjectionBytes = newGaugeVec("clustarr_library_projection_bytes",
		"Bytes a library feed source holds of its kind's objects: a hash per projection and the kept values, by kind and consumer.", "kind", "consumer")
	// The manager's byte cache of library objects (the ADR-0025 batch, E4):
	// what it holds, and its Gets answered from it or from the store.
	LibraryCacheBytes = newGaugeVec("clustarr_library_cache_bytes",
		"Bytes the manager's library byte cache counts against its limit: the objects' compressed JSON, their keys and each entry's own cost.")
	// LibraryCacheRawBytes is the held objects' JSON as the store answered
	// it, before compression: with LibraryCacheBytes, the ratio the
	// dictionaries reach.
	LibraryCacheRawBytes = newGaugeVec("clustarr_library_cache_raw_bytes",
		"Bytes of stored JSON the manager's library byte cache holds, counted before compression.")
	// LibraryRelayed counts the library changes the manager's leader
	// relayed from the store's feed to the bus (events.StreamLibrary), by
	// kind and outcome: published, or duplicate (the stream already held
	// the Msg-Id: a republish after a restart or a handover).
	LibraryRelayed = newCounterVec("clustarr_library_relayed_total",
		"Library changes relayed from the store's feed to the bus, by kind and outcome (published, duplicate).", "kind", "outcome")
	// LibraryRelayRelists counts the relist markers the relay published: a
	// kind whose feed was trimmed past the relay's position, so consumers
	// list it again.
	LibraryRelayRelists = newCounterVec("clustarr_library_relay_relists_total",
		"Relist markers the library relay published: a kind's feed trimmed past its position, by kind.", "kind")
	// LibraryEventsRelayed counts the library events the leader relayed
	// from the store's event outbox (library.event) to the bus, by kind,
	// event and outcome (published, duplicate). Its lag is
	// LibraryFeedLag{consumer="relay-events"}. Never labelled by the
	// object: kind and event are registry names.
	LibraryEventsRelayed = newCounterVec("clustarr_library_events_relayed_total",
		"Library events relayed from the store's event outbox to the bus, by kind, event and outcome (published, duplicate).", "kind", "event", "outcome")
	// NotifySent counts the webhook posts the notifier made that the
	// webhook accepted, by the event's kind and name.
	NotifySent = newCounterVec("clustarr_notify_sent_total",
		"Notifications the webhook accepted, by the library event's kind and name.", "kind", "event")
	// NotifyFailed counts the posts that did not succeed, by kind, event
	// and outcome: retry (a 5xx, a 429 or no answer; redelivered with
	// backoff) or discarded (a 4xx other than 429, or a message that could
	// not be read; dead-lettered).
	NotifyFailed = newCounterVec("clustarr_notify_failed_total",
		"Notification posts that failed, by the library event's kind and name and outcome (retry, discarded).", "kind", "event", "outcome")
	// LibraryNotifyQueueUsage is the share of Postgres's LISTEN/NOTIFY queue
	// in use (pg_notification_queue_usage()): above zero only while a
	// listening session lags, and a full queue fails every notifying
	// commit, which is every library write.
	LibraryNotifyQueueUsage = newGaugeVec("clustarr_library_notify_queue_usage_ratio",
		"Share of the library database's LISTEN/NOTIFY queue in use (pg_notification_queue_usage()).")
	// LibraryCacheEntries is how many objects the byte cache holds.
	LibraryCacheEntries = newGaugeVec("clustarr_library_cache_entries",
		"Objects the manager's library byte cache holds.")
	// LibraryCacheLimitBytes is the byte cache's bound as the manager was
	// given it (--library-cache-bytes; the architect's L3): F5 holds the
	// heap against it.
	LibraryCacheLimitBytes = newGaugeVec("clustarr_library_cache_limit_bytes",
		"The manager's library byte cache's bound in bytes (--library-cache-bytes).")
	LibraryCacheHits = newCounterVec("clustarr_library_cache_hits_total",
		"Gets of a library object the manager's byte cache answered, by kind.", "kind")
	LibraryCacheMisses = newCounterVec("clustarr_library_cache_misses_total",
		"Gets of a library object the manager's byte cache did not hold, read from the store, by kind.", "kind")
	// LibraryFeedLag is how long a feed follower has gone without a read
	// that reached the kind's head (the architect's H2): 0 at the head; it
	// grows while the follower is behind or its reads fail.
	LibraryFeedLag = newGaugeVec("clustarr_library_feed_lag_seconds",
		"Seconds since a library feed follower last read to the kind's head, by kind and consumer; 0 at the head.", "kind", "consumer")
	// LibraryFeedIndexWaitTimeouts counts the feed windows a source handed
	// on before the leader's indexer had indexed through them (H1): it
	// waited its bound and delivered anyway.
	LibraryFeedIndexWaitTimeouts = newCounterVec("clustarr_library_feed_index_wait_timeouts_total",
		"Library feed windows a source delivered before the indexer had indexed through them, after waiting its bound, by kind.", "kind")
	// The data service (ADR-0028): the manager's data layer on the wire.
	// DataRequests counts its calls by method and gRPC code, DataRequestSeconds
	// times the ones that answer once (a List's is its whole stream).
	DataRequests = newCounterVec("clustarr_data_requests_total",
		"Calls of the manager's data service, by method and gRPC status code.", "method", "code")
	DataRequestSeconds = newHistogramVec("clustarr_data_request_duration_seconds",
		"Seconds a call of the manager's data service took, by method; a Watch is not timed.",
		[]float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}, "method")
	// DataWatchers is the Watch streams and in-process subscriptions that
	// follow a kind now; DataEvents the changes sent to them; DataWatchDrops
	// the subscriptions ended because they did not keep up.
	DataWatchers = newGaugeVec("clustarr_data_watchers",
		"Subscriptions to a kind's changes on the manager's data layer, by kind.", "kind")
	DataEvents = newCounterVec("clustarr_data_events_total",
		"Changes the manager's data layer sent to its subscribers, by kind.", "kind")
	DataWatchDrops = newCounterVec("clustarr_data_watch_drops_total",
		"Subscriptions the manager's data layer ended because they fell behind their buffer, by kind.", "kind")
	// LibraryInformerRefusals counts the manager's cache refusing an
	// informer, an index or a read of a library kind (the ADR-0025 batch,
	// E5): every one is a reader the queried wiring missed.
	LibraryInformerRefusals = newCounterVec("clustarr_library_informer_refusals_total",
		"Informers, indexes and cache reads of a library kind the manager's cache refused, by kind.", "kind")
	LibraryFeedCatchups = newCounterVec("clustarr_library_feed_catchups_total",
		"Catch-ups of a library kind's change feed by version, by kind, consumer and cause (start, expired).", "kind", "consumer", "cause")
	// LibraryIndexRebuildSeconds is how long the last rebuild of a kind's
	// changed indexes took (B2b): reported on its own, so a rebuild cannot
	// hide inside a start (the ADR-0025 batch, A1-21).
	LibraryIndexRebuildSeconds = newGaugeVec("clustarr_library_index_rebuild_seconds",
		"Duration of the last rebuild of a library kind's changed field indexes, in seconds, by kind.", "kind")
	// LibraryIndexDrift counts, per kind and index, an audit pass's object
	// whose stored index rows differ from what the index's extractor answers
	// for it (the ADR-0025 batch, C4): the indexer missed a change.
	LibraryIndexDrift = newCounterVec("clustarr_library_index_drift_total",
		"Audited library objects whose stored index rows differ from their extractor's answer, by kind and index.", "kind", "ix")
	LibraryIndexRowsWritten = newCounterVec("clustarr_library_index_rows_written_total",
		"Objects whose library index rows the indexer wrote, by kind.", "kind")
	LibraryOwnershipErrors = newCounterVec("clustarr_library_ownership_errors_total",
		"Library writes the ownership observer could not check (an unreadable ownership record, a panic), by kind.", "kind")
	// LibraryRelistsTotal counts a start that found a library kind's
	// sequence behind its stored cursor (cause backwards-at-start: a
	// failover that lost commits, a restore) and replayed the kind whole.
	// It counted the informers' relists until the informers went
	// (2026-12-02); a feed follower's catch-up is
	// clustarr_library_feed_catchups_total.
	LibraryRelistsTotal = newCounterVec("clustarr_library_relists_total",
		"Starts that found a library kind's sequence behind its stored cursor and replayed it whole, by kind and cause (backwards-at-start).", "kind", "cause")
	// The library collector (ADR-0025, part 4): what made it look, how it
	// learned whether each owner is there, and what it deleted. Its
	// apiserver checks were 24 a second on talos before it worked from
	// events (2026-11-28); settled they are now zero.
	LibraryCollectRunsTotal = newCounterVec(
		"clustarr_library_collect_runs_total",
		"Library collector runs, by trigger (sweep, event).",
		"trigger",
	)
	LibraryCollectChecksTotal = newCounterVec(
		"clustarr_library_collect_checks_total",
		"Owner existence checks by the library collector, by source (cache, apiserver, store).",
		"source",
	)
	LibraryCollectDeletedTotal = newCounterVec(
		"clustarr_library_collect_deleted_total",
		"Library objects the collector deleted because every owner was gone, by kind.",
		"kind",
	)

	// TranscodeDispatches counts transcode dispatches by class and outcome
	// (published, republished, unclaimed, withdrawn, lost).
	TranscodeDispatches = newCounterVec(
		"clustarr_transcode_dispatches_total",
		"Transcode dispatches by class and outcome.",
		"class", "outcome",
	)
)

// Subtitle telemetry, used by caption.
var (
	// SubtitleFetchesTotal counts subtitle fetch attempts, by provider,
	// language and outcome.
	SubtitleFetchesTotal = newCounterVec(
		"clustarr_subtitle_fetches_total",
		"Total subtitle fetch attempts, by provider, language and outcome.",
		"provider", "language", "outcome",
	)

	// ProviderQuotaRemaining is the remaining daily quota for a subtitle
	// provider, by provider.
	ProviderQuotaRemaining = newGaugeVec(
		"clustarr_provider_quota_remaining",
		"Remaining provider quota for the day, by provider.",
		"provider",
	)
)

// Object stores (artwork design §B.5 as amended 2026-10-07), labelled by
// bucket (clustarr-artwork, clustarr-fingerprints) and, for artwork, by
// variant (original, overlay).
var (
	// ObjectOrphanBlobsPurgedTotal counts blobs the orphan purge deleted,
	// by bucket: blobs no record names (a Put whose record write failed and
	// whose own clean-up failed too, or a replaced blob whose delete
	// failed).
	ObjectOrphanBlobsPurgedTotal = newCounterVec(
		"clustarr_object_orphan_blobs_purged_total",
		"Total orphaned object-store blobs purged, by bucket.",
		"bucket",
	)

	// ObjectHollowRecordsRemovedTotal counts records the orphan purge
	// removed because the blob store did not hold the blob they named, by
	// bucket: the object is written again by its writer.
	ObjectHollowRecordsRemovedTotal = newCounterVec(
		"clustarr_object_hollow_records_removed_total",
		"Total object-store records removed because their blob was not held, by bucket.",
		"bucket",
	)

	// ObjectBlobWaitsTotal counts Gets that found the blob their record
	// names missing at first, by bucket and outcome: "found" once a later
	// read found it (a filer that had not yet learned of a blob another
	// filer wrote), "missing" when the wait ran out.
	ObjectBlobWaitsTotal = newCounterVec(
		"clustarr_object_blob_waits_total",
		"Total object reads that waited for a blob their record named, by bucket and outcome.",
		"bucket", "outcome",
	)

	// ObjectStoreBytes and ObjectStoreMaxBytes are each object store's size
	// (the sum of its records' sizes) and budget, read by the manager's
	// maintenance loop.
	ObjectStoreBytes = newGaugeVec(
		"clustarr_object_store_bytes",
		"Bytes each object store's live objects hold.",
		"bucket",
	)
	ObjectStoreMaxBytes = newGaugeVec(
		"clustarr_object_store_max_bytes",
		"Each object store's budget in bytes; 0 is none.",
		"bucket",
	)

	// ObjectsEvictedTotal counts the objects the maintenance loop deleted
	// from a store, by bucket and why: reason is "capacity" (a cache store
	// nearly full gave up its oldest) or "unreferenced" (nothing the library
	// holds names it any more).
	ObjectsEvictedTotal = newCounterVec(
		"clustarr_objects_evicted_total",
		"Total objects the maintenance loop deleted from an object store, by bucket and reason.",
		"bucket", "reason",
	)

	// ObjectPutErrorsTotal counts failed object-store writes, by bucket and
	// reason: "timeout" (the caller's context ended), "blob" (the blob
	// store refused or failed the bytes) or "index" (the record's write
	// failed). Recorded by whichever process wrote.
	ObjectPutErrorsTotal = newCounterVec(
		"clustarr_object_put_errors_total",
		"Total failed object-store writes, by bucket and reason.",
		"bucket", "reason",
	)

	// ObjectOrphanBytesPurgedTotal counts the bytes those purges freed, by
	// bucket.
	ObjectOrphanBytesPurgedTotal = newCounterVec(
		"clustarr_object_orphan_bytes_purged_total",
		"Total bytes of orphaned object-store blobs purged, by bucket.",
		"bucket",
	)

	// ArtworkObjects is the artwork bucket's objects at the reaper's last
	// sweep, by variant and metadata version ("none" for an object stored
	// before metadata existed): the backfill's progress.
	ArtworkObjects = newGaugeVec(
		"clustarr_artwork_objects",
		"Artwork objects at the last reaper sweep, by variant and metadata version.",
		"variant", "meta_version",
	)

	// ArtworkAuditTasksTotal counts the fetch and render tasks the reaper's
	// audit published, by variant and reason (missing, digest, meta).
	ArtworkAuditTasksTotal = newCounterVec(
		"clustarr_artwork_audit_tasks_total",
		"Total artwork repair and backfill tasks the reaper's audit published, by variant and reason.",
		"variant", "reason",
	)
)

// Work-queue telemetry, shared by every NATS consumer across services.
var (
	// WorkQueuePending is the backlog of a durable consumer, by stream and
	// consumer: NumPending + NumAckPending, the autoscaling input. The
	// manager's leader sets it every 30 s (app/autoscale/extmetrics.
	// QueueGauge) from the same ConsumerInfo the External Metrics API
	// serves as clustarr_consumer_lag.
	WorkQueuePending = newGaugeVec(
		"clustarr_work_queue_pending",
		"Pending messages in the work queue, by stream and consumer.",
		"stream", "consumer",
	)

	// ConsumerPending is a durable's NumPending: undelivered messages
	// matching its filters (split §9.0 as amended 2026-10-07). Set beside
	// WorkQueuePending by QueueGauge.
	ConsumerPending = newGaugeVec(
		"clustarr_consumer_pending",
		"Messages matching a durable's filters not yet delivered (NumPending), by stream and consumer.",
		"stream", "consumer",
	)

	// ConsumerAckPending is a durable's NumAckPending: delivered and not
	// settled -- in a handler, waiting out a delayed nak, or lapsed.
	ConsumerAckPending = newGaugeVec(
		"clustarr_consumer_ack_pending",
		"Messages delivered and not settled (NumAckPending), by stream and consumer.",
		"stream", "consumer",
	)

	// ConsumerWaiting is a durable's NumWaiting: open pull requests, idle
	// capacity, never part of the lag.
	ConsumerWaiting = newGaugeVec(
		"clustarr_consumer_waiting",
		"Open pull requests on a durable (NumWaiting), idle capacity, by stream and consumer.",
		"stream", "consumer",
	)

	// ConsumerMaxAckPending is a durable's MaxAckPending: its cap on
	// unsettled deliveries across every process.
	ConsumerMaxAckPending = newGaugeVec(
		"clustarr_consumer_max_ack_pending",
		"A durable's cap on unsettled deliveries across every process (MaxAckPending), by stream and consumer.",
		"stream", "consumer",
	)

	// StreamFillRatio is a stream's stored bytes over its MaxBytes, by
	// stream: the manager's leader sets it every 30 s (QueueGauge) from
	// STREAM.INFO. A single-node memory stream is DiscardOld, so at 1 it
	// is dropping its oldest messages, which lag cannot show (S10).
	StreamFillRatio = newGaugeVec(
		"clustarr_stream_fill_ratio",
		"A stream's stored bytes over its MaxBytes, by stream; 1 means a DiscardOld stream is dropping its oldest messages.",
		"stream",
	)

	// WorkHandledTotal counts work items a consumer finished handling, by
	// consumer and outcome (ok, retry, discard, ...).
	WorkHandledTotal = newCounterVec(
		"clustarr_work_handled_total",
		"Total work items handled, by consumer and outcome.",
		"consumer", "outcome",
	)

	// WorkDuration is how long a single work item takes to handle, by
	// consumer.
	WorkDuration = newHistogramVec(
		"clustarr_work_duration_seconds",
		"Duration of work handling in seconds, by consumer.",
		durationBucketsShort,
		"consumer",
	)

	// BusMutedTotal counts InProgress and Nak calls the bus did not send
	// because their delivery had lapsed and been redelivered, by durable
	// and op (in_progress, nak).
	BusMutedTotal = newCounterVec(
		"clustarr_bus_muted_total",
		"Settlements a lapsed delivery attempted and the bus muted, by durable and op.",
		"durable", "op",
	)

	// BusLapsedHandlers is how many of a subscription's handlers have lapsed
	// and still run, by durable: at most its slots (split §9.3).
	BusLapsedHandlers = newGaugeVec(
		"clustarr_bus_lapsed_handlers",
		"Handlers past their delivery's deadline that still run, by durable.",
		"durable",
	)

	// BusSaturated is 1 while a subscription's lapsed handlers hold its
	// every slot, by durable: it fetches nothing then, and the bus liveness
	// check fails once that outlasts the handler budget (S1).
	BusSaturated = newGaugeVec(
		"clustarr_bus_saturated",
		"1 while lapsed handlers hold every slot of a subscription, by durable.",
		"durable",
	)

	// NATSAsyncErrorsTotal counts a NATS connection's asynchronous errors by
	// kind: a slow consumer dropping messages (a Serve responder, a KV watch,
	// a Fetch inbox), a permission violation, a disconnect with an error, or
	// anything else. Never labelled by subject: subjects carry media keys.
	NATSAsyncErrorsTotal = newCounterVec(
		"clustarr_nats_async_errors_total",
		"Asynchronous NATS connection errors, by kind.",
		"kind",
	)

	// NATSDroppedMessages is how many messages nats.go has dropped from one
	// core subscription's client-side buffer as a slow consumer, by the
	// subscription's bounded name: a responder's RPC verb or a core
	// subscription's subscribed pattern, never a message's subject
	// (ADR-0020 §3). Non-zero in steady state means the pending limits are
	// too small or a callback does work it should hand to a goroutine.
	NATSDroppedMessages = newGaugeVec(
		"clustarr_nats_dropped_messages",
		"Messages dropped from a core subscription's buffer as a slow consumer, by subscription.",
		"subscription",
	)

	// NATSLeaders is how many replicated streams and durables each NATS
	// server leads, by server and kind (stream, consumer), as the manager's
	// leader balancer last sampled them.
	NATSLeaders = newGaugeVec(
		"clustarr_nats_leaders",
		"Replicated JetStream streams and durables each NATS server leads, by server and kind.",
		"server", "kind",
	)

	// NATSLeaderLoadRatio is each NATS server's share (0 to 1) of the
	// measured JetStream work it leads: traffic, stored bytes and assets, a
	// third each (natsbus leader balancing). Even is 1/servers.
	NATSLeaderLoadRatio = newGaugeVec(
		"clustarr_nats_leader_load_ratio",
		"Share of the measured JetStream work each NATS server leads, by server.",
		"server",
	)

	// NATSLeaderMovesTotal counts the leader balancer's leadership moves,
	// by kind (stream, consumer) and result: moved, elsewhere (another
	// follower took it), unconfirmed, refused or failed.
	NATSLeaderMovesTotal = newCounterVec(
		"clustarr_nats_leader_moves_total",
		"JetStream leadership moves the manager's leader balancer made, by kind and result.",
		"kind", "result",
	)
)

// Controller telemetry, shared by every reconciler alongside
// controller-runtime's own controller_runtime_reconcile_errors_total.
var (
	// ReconcileErrorsTotal counts reconcile errors, by controller.
	ReconcileErrorsTotal = newCounterVec(
		"clustarr_reconcile_errors_total",
		"Total reconcile errors, by controller.",
		"controller",
	)
)

// Probe queue telemetry (spec 2026-10-06 §6.6). The probe's requests are
// counted as clustarr_record_requests_total{remediation="probe"}, which
// replaced the split's own probe request counter (loop spec 2026-10-06
// §4.12).
var (
	// ProbeDuration is how long the import domain's probe worker took per
	// task, by lane and outcome (probed, failed, transient, abandoned,
	// superseded).
	ProbeDuration = newHistogramVec(
		"clustarr_probe_duration_seconds",
		"Duration of MediaFile probes in seconds, by lane and outcome.",
		durationBucketsShort,
		"lane", "outcome",
	)
)

// Records protocol telemetry (loop spec 2026-10-06 §4.15). The manager alone
// counts these; pool, graft and markers pods export none. lane is high, low
// or none; op is get, request, withdraw, decode, publish or watch.
var (
	RecordRequestsTotal = newCounterVec(
		"clustarr_record_requests_total",
		"Total records-bucket requests the remediation loop wrote, by remediation and lane.",
		"remediation", "lane",
	)
	RecordIncorporationsTotal = newCounterVec(
		"clustarr_record_incorporations_total",
		"Total worker records the remediation loop incorporated, by remediation and record state.",
		"remediation", "state",
	)
	RecordTimeoutsTotal = newCounterVec(
		"clustarr_record_timeouts_total",
		"Total requests that outlived their remediation's request timeout, by remediation.",
		"remediation",
	)
	RecordErrorsTotal = newCounterVec(
		"clustarr_record_errors_total",
		"Total records-bucket operations that failed, by remediation and operation.",
		"remediation", "op",
	)
)

// Agent write refusals (ADR-0019 §9.2). pkg/k8s.ReadOnly counts every
// Kubernetes write it refuses, by verb (create, update, patch, apply,
// delete, deleteAllOf, or <subresource>/<verb>). Agents never write the
// Kubernetes API, so any value above zero is a bug.
var (
	AgentWriteRefusedTotal = newCounterVec(
		"clustarr_agent_write_refused_total",
		"Kubernetes writes an agent attempted and the read-only client refused (ADR-0019); any value above zero is a bug.",
		"verb",
	)
)

// Manager leadership (control-plane placement design §5.4). With three
// manager replicas only the leader reconciles, and leader-only gauges (the
// dispatch ledger, the queue gauge) appear on its /metrics alone; this one
// is on every replica, 1 on the leader, so a dashboard can tell which.
var (
	ManagerLeader = newGaugeVec(
		"clustarr_manager_leader",
		"1 on the manager replica holding the lease, 0 on a standby.",
	)
)

// Dispatch admission (ADR-0019 §5.4, §5.5). The manager's leader sets both
// from app/dispatch's ledger; they are dashboards' and alerts', never an HPA
// metric: the HPA sees only work an agent can take.
var (
	// DispatchWaiting is how many CRs wait to dispatch to a durable: due,
	// not admitted (Budget, Paced, NoAgent, NoCapableAgent, ...), by
	// consumer.
	DispatchWaiting = newGaugeVec(
		"clustarr_dispatch_waiting",
		"Dispatches the manager has not yet admitted to a durable, by consumer.",
		"consumer",
	)
	// DispatchUnattended is 1 while a dispatched durable is unattended:
	// pending work with no pull open and no progress for two minutes, or no
	// agent of its domain present, by consumer.
	DispatchUnattended = newGaugeVec(
		"clustarr_dispatch_unattended",
		"1 while a dispatched durable has work and no agent taking it, by consumer.",
		"consumer",
	)
)

// Intake (ADR-0019 §4.3, §8.4): what the manager's leader-only intake
// consumers decided of what agents proposed.
var (
	// IntakeCandidatesTotal counts grab candidates by how their owner's pass
	// settled them: incorporated, pended, refused, or timedOut (no pass
	// settled it within the handler budget; redelivered).
	IntakeCandidatesTotal = newCounterVec(
		"clustarr_intake_candidates_total",
		"Grab candidates the manager's intake handled, by outcome.",
		"outcome",
	)
	// IntakeScanTotal counts library-scan observations by kind (present,
	// missing, unmatched, orphanPart) and outcome (applied, retried,
	// discarded, unapplied).
	IntakeScanTotal = newCounterVec(
		"clustarr_intake_scan_total",
		"Library-scan observations the manager's intake handled, by kind and outcome.",
		"kind", "outcome",
	)
)

// Task events (ADR-0019 §8.2): JetStream's nak and term advisories and its
// sampled ack metrics of every task the manager dispatches, read by the
// leader's advisory intake. consumer is a durable's name (a transcode pool's
// or an engine instance's included: bounded by profiles, classes and
// DownloadClients, never by an item).
var (
	// TaskEventsTotal counts advisories by consumer, kind (nak, term) and
	// outcome: recorded (delivery state written to the book), stale (a
	// newer dispatch exists), unresolved (no CR found), metricsOnly (a nak
	// between the first and the last).
	TaskEventsTotal = newCounterVec(
		"clustarr_task_events_total",
		"Nak and term advisories of dispatched tasks, by consumer, kind and outcome.",
		"consumer", "kind", "outcome",
	)
	// TaskAckDelay is the sampled time from delivery to ack, by consumer
	// (SampleFrequency: 10% of a dispatched durable's acks, all of an
	// engine's).
	TaskAckDelay = newHistogramVec(
		"clustarr_task_ack_delay_seconds",
		"Sampled delivery-to-ack time of dispatched tasks in seconds, by consumer.",
		durationBucketsLong,
		"consumer",
	)
	// TaskDeliveries is the sampled delivery count of an acked task, by
	// consumer.
	TaskDeliveries = newHistogramVec(
		"clustarr_task_deliveries",
		"Sampled deliveries an acked dispatched task took, by consumer.",
		[]float64{1, 2, 3, 4, 5, 8, 12, 16, 20},
		"consumer",
	)
)

// Grabs (ADR-0019 §6.7, §6.14): what the manager's downloads stage owed the
// engines and the release index's blocklist.
var (
	// BlocklistCallsTotal counts clustarr.rpc.index.blocklist calls by op
	// (block, unblock) and outcome (applied, stale, error).
	BlocklistCallsTotal = newCounterVec(
		"clustarr_blocklist_calls_total",
		"Blocklist calls the manager made to the release index, by op and outcome.",
		"op", "outcome",
	)
	// EngineCommandsTotal counts engine commands the manager published, by
	// desired state (present, absent, resync) and outcome (published,
	// republished, error).
	EngineCommandsTotal = newCounterVec(
		"clustarr_engine_commands_total",
		"Engine commands the manager published, by desired state and outcome.",
		"desired", "outcome",
	)
	// EngineCommandAdoptionsTotal counts download entries whose command was
	// issued before the command hash was recorded (set 17) and that a
	// manager took as issued with their current desired state, each once
	// a process.
	EngineCommandAdoptionsTotal = newCounterVec(
		"clustarr_engine_command_adoptions_total",
		"Download entries issued before their command hash was recorded, taken as issued with their current desired state, once each a process.",
	)
	// EngineCommandsUnhashed is the live download entries a manager has
	// adopted that still carry no command hash: when it stays at zero, the
	// adoption path can come out.
	EngineCommandsUnhashed = newGaugeVec(
		"clustarr_engine_commands_unhashed",
		"Live download entries adopted without a recorded command hash that still carry none.",
	)
)
