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

package guards

// The closed lists of periodic work (the ADR-0025 batch, C8; Amendment 1's
// A1-19; the architect on C5 and C7). Whole-library sweeps went in C1-C7:
// what comes back on a clock now is listed here, each line with its class
// and its reason, so a new periodic thing is a reviewed line, never a
// quiet sweep. Three lists:
//
//   - tickers: every time.NewTicker, time.Tick, a clock's NewTicker,
//     wait.Until/JitterUntil/Poll*, and a for loop that waits a constant
//     period with time.After, NewTimer, AfterFunc or Sleep (a ticker under
//     another name) in the production code, by file and enclosing function;
//   - constRequeues: every reconciler result that requeues after a constant
//     period (RequeueAfter: someConst), which a ticker guard cannot see;
//   - passTimeDues: every due a planner or stage builds as the pass's own
//     time plus a constant period. Each is a one-shot after an event or a
//     retry; a recurring per-key due is phased by pkg/daily, never a fixed
//     period added to the pass time (recurringDues).
//
// Classes:
//   - source-scan: external state read at its source, named with why no
//     event exists (indexer RSS has no push, guides are an XMLTV pull, NFS
//     gives no change notification);
//   - wave-1: a sweep still to be removed, with its replacement and phase;
//   - pace: a rate, not a sweep (the pacer, the due loader, FanOut, the
//     backlog's cycle, the invariants);
//   - in-process: retries, backoffs, leases, heartbeats, metrics, a bus
//     connection's own upkeep.
// No row may re-pass the library.

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/printer"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// periodic is one listed line: its class, the source a source-scan reads,
// and why it is periodic and what would remove it.
type periodic struct {
	Class, Source, Why string
}

const (
	classSourceScan = "source-scan"
	classWave1      = "wave-1"
	classPace       = "pace"
	classInProcess  = "in-process"
)

// tickers is every periodic call in app, pkg, internal, cmd and ui, by
// "<file>:<enclosing func>".
var tickers = map[string]periodic{
	"app/grab/engine/usenet/budget.go:(*BudgetApplier).Start":                     {Class: classInProcess, Why: "Re-watches the engine's bandwidth budget record after its watch ends, budgetRetry later; a rewatch, the budget itself arrives as watch events."},
	"app/import/worker/probe/probetest/probetest.go:(*Agent).Wait":                {Class: classInProcess, Why: "Test support compiled with the package: polls a fake agent's state every 10 ms until a test's condition holds."},
	"app/indexer/manager/facadekey.go:facadeKeyRunnable":                          {Class: classInProcess, Why: "Retries reading the indexer facade's API-key Secret every facadeKeyRetry until it exists; a startup retry."},
	"app/livetv/tuner/artwork.go:(*Tuner).lookupArt":                              {Class: classPace, Why: "Spaces one render's programme-artwork lookups artLookupInterval apart against the provider; a rate on one pass's queue, not a sweep."},
	"app/remediation/lists.go:(*wakeTable).listedFirst":                           {Class: classInProcess, Why: "Waits in 20 ms steps, bounded, for every kind's initial list to have been seen at a start; a startup wait on in-memory flags."},
	"app/transcode/grafttask/serve.go:waitClaim":                                  {Class: classInProcess, Why: "Polls a graft task's claim every claimPoll while one Job waits to be claimed; bounded by the Job's wait."},
	"internal/cli/manager/applied.go:newApplied":                                  {Class: classInProcess, Why: "Retries opening the applied-versions record every appliedOpenRetry until the bucket exists; a startup retry."},
	"pkg/download/usenet/grant.go:(*job).takeGrant":                               {Class: classInProcess, Why: "Polls the connection ledger every ledgerPollInterval while one job waits for a grant; ends with the grant."},
	"pkg/download/usenet/priority.go:(*job).waitWhilePaused":                      {Class: classInProcess, Why: "Polls a paused job's state every turnPollInterval until it is resumed or ends; one job's wait."},
	"pkg/dubs/dubs.go:(*Index).Run":                                               {Class: classInProcess, Why: "Re-watches the dubs bucket rewatchDelay after its watch ends; a rewatch, the entries arrive as watch events."},
	"pkg/events/contracttest/contracttest.go:(*collector).waitFor":                {Class: classInProcess, Why: "Test support compiled with the package: polls collected deliveries every 20 ms until a contract test's count is met or it times out."},
	"pkg/events/contracttest/contracttest.go:waitUntil":                           {Class: classInProcess, Why: "Test support compiled with the package: polls a contract test's condition every 10 ms."},
	"pkg/events/contracttest/pull.go:testPullInProgress":                          {Class: classInProcess, Why: "Test support compiled with the package: a contract test's fixed waits between in-progress acks."},
	"pkg/events/contracttest/requeue.go:testRequeueKeepsAFinishedOrRefusedResult": {Class: classInProcess, Why: "Test support compiled with the package: a contract test's fixed waits and timeouts."},
	"pkg/events/contracttest/requeue.go:testRequeueOnStop":                        {Class: classInProcess, Why: "Test support compiled with the package: a contract test's fixed waits and timeouts."},
	"pkg/events/contracttest/rpc.go:(*blockingResponder).waitRunning":             {Class: classInProcess, Why: "Test support compiled with the package: polls a responder's state every 5 ms until a deadline."},
	"pkg/events/contracttest/saturation.go:testLapsedCannotExtend":                {Class: classInProcess, Why: "Test support compiled with the package: a contract test's fixed waits and timeouts."},
	"pkg/events/contracttest/slots.go:testDrain":                                  {Class: classInProcess, Why: "Test support compiled with the package: a contract test's fixed waits and timeouts."},
	"pkg/events/membus/membus.go:(*Bus).WatchDeadLetters":                         {Class: classInProcess, Why: "The in-memory bus (tests and local runs): polls its own dead letters every pollInterval on its injected clock."},
	"pkg/events/membus/membus.go:(*Bus).consume":                                  {Class: classInProcess, Why: "The in-memory bus (tests and local runs): a consumer polls its own in-memory stream every pollInterval on its injected clock."},
	"pkg/events/membus/pull.go:(*puller).Next":                                    {Class: classInProcess, Why: "The in-memory bus (tests and local runs): a pull waits pollInterval on its injected clock for a message."},
	"pkg/events/natsbus/bind.go:(*Bus).bindConsumer":                              {Class: classInProcess, Why: "Retries binding a consumer every bindPoll until the manager has ensured it (subscriptions bind, never create); a startup retry."},
	"pkg/events/natsbus/deadletter.go:(*Bus).runWatcher":                          {Class: classInProcess, Why: "Retries the dead-letter fetch fetchRetry after an error; a retry, the letters arrive by fetch."},
	"pkg/events/natsbus/leaders.go:(*balancer).move":                              {Class: classInProcess, Why: "Polls a stream's leader every leaderPoll, until a deadline, after asking it to step down; one move's wait."},
	"pkg/events/natsbus/subscription.go:(*subscription).pullLoop":                 {Class: classInProcess, Why: "Retries a failed fetch fetchRetry later; a retry, messages arrive by fetch."},
	"pkg/grouplang/grouplang.go:(*Index).Run":                                     {Class: classInProcess, Why: "Re-watches the group-language bucket rewatchDelay after its watch ends; a rewatch, the entries arrive as watch events."},
	"pkg/library/libindex/indexer.go:(*Indexer).run":                              {Class: classInProcess, Why: "Retries a kind's index catch-up 5 s after an error; a retry, the follow itself is the change feed's."},
	"app/autoscale/extmetrics/gauge.go:(*QueueGauge).Start":                       {Class: classInProcess, Why: "Every DefaultGaugeInterval (30 s) republishes the per-consumer queue gauges the agents' HPAs scale on, read from JetStream consumer info; telemetry."},
	"app/caption/controller/subtitleprofile/wake.go:(*Wake).Start":                {Class: classInProcess, Why: "Debounce tick: turns pending signals into at most one generic reconcile event per debounce period; no read."},
	"app/caption/worker/fetch/search.go:(*Worker).download":                       {Class: classInProcess, Why: "Every HeartbeatInterval acks a subtitle download in progress while the provider call runs; progress of in-flight work."},
	"app/catalog/agent/metadata/supervise.go:superviseGateway":                    {Class: classInProcess, Why: "Every gatewayRebuildEvery (15 s) lists the small MetadataProvider settings kind from the cache and rebuilds the gateway only when its fingerprint changed; a watch on the kind would remove it."},
	"app/catalog/artwork/reaper.go:(*Reaper).Start":                               {Class: classInProcess, Why: "Retries a failed start check a minute on, until it completes; the delete is the event since E7 (the custom resources' informers, the library kinds' feeds through libfeed.RunDeletes), and the whole sweep runs only at a library follower's first start or past the feed's trim."},
	"app/catalog/metadata/artwork/handler.go:KeepAlive":                           {Class: classInProcess, Why: "Every interval acks the artwork-fetch message in progress while the handler runs; progress of in-flight work."},
	"app/dispatch/ledger.go:(*Ledger).Start":                                      {Class: classInProcess, Why: "Every TickInterval (10 s) lapses reservations in its in-memory books, detects unattended durables and sets metrics, with an audit every AuditInterval; lease expiry of in-memory state."},
	"app/grab/engine/progress.go:(*ProgressPublisher).Start":                      {Class: classInProcess, Why: "Every DefaultProgressInterval (1 s) samples the engine's own transfers and publishes their progress; progress reporting of in-flight work."},
	"app/grab/engine/report.go:(*Reporter).Start":                                 {Class: classInProcess, Why: "Every 10 s writes the engine's transfer reports from its own memory, with the engine record every EngineRecordInterval; heartbeat of the engine's state."},
	"app/import/worker/fileimport/process.go:(*Worker).videoHealth":               {Class: classInProcess, Why: "Every HeartbeatInterval acks the import task in progress while the video health probe runs; progress of in-flight work."},
	"app/import/worker/fileimport/recyclebin.go:keepAlive":                        {Class: classInProcess, Why: "Every HeartbeatInterval acks the recycle-bin sweep task in progress until stopped; progress of in-flight work."},
	"app/import/worker/fileimport/worker.go:(*Worker).keepAlive":                  {Class: classInProcess, Why: "Every HeartbeatInterval acks an import task in progress during a long step; progress of in-flight work."},
	"app/import/worker/importlist/worker.go:(*Worker).keepAlive":                  {Class: classInProcess, Why: "Every heartbeatInterval (20 s) acks an import-list sync in progress until it returns; progress of in-flight work, a paced list outlasting the consumer's AckWait."},
	"ui/auth.go:(*Server).pinToken":                                               {Class: classInProcess, Why: "Asks plex.tv for one sign-in's token at most three times, 500 ms apart: the browser can come back before plex.tv records it; bounded by one request."},
	"app/import/worker/importlist/watch.go:(*Worker).Watch":                       {Class: classSourceScan, Source: "Plex's cloud, for the newest title and length of each watchlist a Plex list reads, and a custom list's feed; neither announces a change", Why: "Every watchTick (5 s) the import agent lists the import lists, a handful of a settings kind, from its cache and asks after each Plex or custom list whose spec.refreshInterval (15 s at the least) has passed, with the last answer's validators; a list is synced only when an answer differs."},
	"app/import/worker/nfo/worker.go:(*Worker).keepAlive":                         {Class: classInProcess, Why: "Every HeartbeatInterval acks an NFO write task in progress until stopped; progress of in-flight work."},
	"app/trailers/agent/look.go:(*Looker).keepAlive":                              {Class: classInProcess, Why: "Every heartbeat (20 s) acks a trailer task in progress until stopped; progress of in-flight work, a fetch outlasting the consumer's AckWait."},
	"app/recommend/controller/collections.go:(*Collections).Run":                  {Class: classInProcess, Why: "Every keepEvery (2 min) lists the recommended PlexCollections from the cache, a handful of a settings kind, and applies each one's picks record as its members and rows; a person the feed says did something is kept at once through Touch. A watch on the clustarr-recommend bucket would remove the period."},
	"app/recommend/controller/due.go:(*Due).Run":                                  {Class: classInProcess, Why: "Every dueEvery (30 s) looks at the due records it holds in memory, one for each person a recommended collection names, and publishes a person's turn once they have been quiet DueQuiet (10 min); a debounce of the feed's events, which arrive through Note."},
	"app/recommend/agent/holders.go:(*Holders).Run":                               {Class: classInProcess, Why: "Opens the models' object-store watch again watchAgain (10 s) after it ended or a model could not be read; the watch itself is what delivers, and replays what stands. Nothing is polled while it runs."},
	"app/recommend/controller/models.go:(*Models).Run":                            {Class: classInProcess, Why: "Every modelsEvery (5 min) says whether a library's recommendation model or the public ratings are due, from the catalog pass's index, the models' object records and what it last asked; a model's age and the once-a-day floor are clock facts no watch delivers."},
	"app/recommend/search/search.go:(*Searcher).Run":                              {Class: classInProcess, Why: "Every refreshEvery (5 min) reads the recommend catalog, which the loader keeps in memory for its own TTL, and makes the library search's index anew, asking the embedding model for changed plots only. A watch on the clustarr-recommend-catalog bucket would remove the period."},
	"app/recommend/agent/build.go:keepAlive":                                      {Class: classInProcess, Why: "Every heartbeat (20 s) acks a recommendation build in progress until stopped; progress of in-flight work, a model's answer outlasting the consumer's AckWait."},
	"app/remediation/trailers/forget.go:(*Forgetter).Start":                       {Class: classSourceScan, Source: "the clustarr-trailers bucket's keys against the Movies and Series in the cache", Why: "Every ForgetEvery (1 h) the leader compares the trailer records' keys with the Movies and Series in its cache and asks the agent to remove the records of the gone ones: a deleted item is passed by no stage, so nothing else finds them."},
	"app/import/worker/rescan/worker.go:(*gateway).call":                          {Class: classInProcess, Why: "Every identifyBeat writes the scan's heartbeat while a metadata identify request is outstanding; progress of in-flight work."},
	"app/indexer/agent/facadekey.go:(*FacadeKeys).Run":                            {Class: classInProcess, Why: "Every FacadeKeyRereadInterval (30 s) re-reads one API-key Secret live (agents cache none) into memory; a credential reload, not a sweep."},
	"app/indexer/agent/sweeper.go:indexSweeper.Start":                             {Class: classInProcess, Why: "Every IndexSweepInterval (10 min) deletes release-index rows older than IndexRetention with one predicate delete; retention expiry, no read of the set."},
	"app/indexer/clientcache/clientcache.go:(*ClientCache).WatchSessions":         {Class: classInProcess, Why: "Every client TTL prunes expired entries from the in-memory client cache, and re-watches the sessions KV bucket after a failure; cache expiry of in-memory state."},
	"app/intake/advisory/intake.go:(*Intake).sweep":                               {Class: classInProcess, Why: "Every sweepInterval (5 s) annotates terminated tasks whose copy never arrived and expires the Msg-Id index, all in memory; debounce and expiry."},
	"app/livetv/relay/relay.go:(*Relay).watchMedia":                               {Class: classInProcess, Why: "A few times per MediaStallTimeout checks the stream's ring for PCR silence and ends the connection if stalled; watchdog on in-memory state."},
	"app/livetv/tuner/tuner.go:(*Tuner).Start":                                    {Class: classSourceScan, Source: "IPTV provider playlist, account and XMLTV guide fetches over HTTP; the provider offers no push", Why: "Every second dispatches each provider's due account, playlist and guide fetches, which pull the IPTV provider over HTTP; the provider has no push."},
	"app/maintenance/fill.go:(*ObjectStores).fillLoop":                            {Class: classInProcess, Why: "Every DefaultFillInterval (10 min) reads each object store's size against its byte limit for two gauges; metrics, one stream info per store."},
	"app/maintenance/objectstores.go:(*ObjectStores).Start":                       {Class: classWave1, Why: "Every DefaultReapInterval (6 h) purges orphaned chunks in every object-store stream and audits each store: a whole-object-store scan, the kind that drove the NATS leader's memory spikes in October 2026; it reads no library kind. Wave 1, not this batch, and the next candidate after it: per-object deletes would replace it."},
	"app/remediation/backlog.go:(*CaptionBacklog).Start":                          {Class: classPace, Why: "Every captionBacklogEvery (30 s) reads the caption fetch consumer's pending count to gate how much caption work is planned; a rate gate on the queue."},
	"app/remediation/dueloader.go:(*dueSource).Start":                             {Class: classPace, Why: "Every dueEvery (1 min) reads one batch of keys due within dueWindow from the due index and adds them to the queue at no more than dueRate a second; the due loader."},
	"app/remediation/fanout.go:(*FanOut).Start":                                   {Class: classPace, Why: "Every second releases up to fanOutRate keys from its pending set into the work queue; a bounded release rate."},
	"app/remediation/invariants.go:(*invariantRunner).Start":                      {Class: classPace, Why: "Every minute runs the invariant whose phased minute has come (each hourly, at fnv(reason)%60): one bounded SQL statement over the library and index tables, at most invariantLimit keys, handed to the fan-out (C4, approved as drift detection)."},
	"app/remediation/kindwatch.go:(*kindWatch).Start":                             {Class: classInProcess, Why: "Polls every informerRetry until the cache has an informer for a watched kind (a CRD not yet installed), then registers its handler; a retry."},
	"app/remediation/pacer.go:(*Pacer).Start":                                     {Class: classPace, Why: "Every pacerTick (1 s) credits the version and audit lanes and releases keys at their bounded rates, paging keys behind the planners and reading counts every pacerStatsEvery; the remediation pacer."},
	"app/remediation/resources.go:(*wakeTable).resourcesListed":                   {Class: classInProcess, Why: "Polls every 20 ms, bounded by a timeout, until each resource kind's handler has seen its initial list; a startup wait on in-memory flags."},
	"app/segments/worker/worker.go:keepAlive":                                     {Class: classInProcess, Why: "Every HeartbeatInterval (30 s) acks the segment-analysis task in progress; progress of in-flight work."},
	"app/transcode/admission/intelwork.go:(*IntelWorkLease).Start":                {Class: classInProcess, Why: "Every IntelWorkRenew renews the intel-work Lease while the in-memory count is positive; lease renewal."},
	"app/transcode/worker/lease.go:(*server).renew":                               {Class: classInProcess, Why: "Every Renew period acks the task in progress and renews the worker's Lease record with compare-and-swap; lease renewal."},
	"app/transcode/worker/telemetry.go:(*telemetry).start":                        {Class: classInProcess, Why: "Every DefaultTelemetryInterval (1 s) flushes the worker's accumulated encode telemetry; metrics publishing."},
	"pkg/busconn/await.go:AwaitTopology":                                          {Class: classInProcess, Why: "Every awaitPoll asks the bus which topology parts are missing until all exist or the wait ends; a startup wait, bounded."},
	"pkg/busconn/keep.go:KeepTopology":                                            {Class: classInProcess, Why: "Every keepInterval (60 s) asks what bus topology is missing and re-ensures it, besides on reconnect; bus-connection upkeep by the lease holder."},
	"pkg/download/usenet/grant.go:(*Client).renewLoop":                            {Class: classInProcess, Why: "Every GrantRenewInterval renews the client's connection grants with the ledger and clears a lost holder's grant; lease renewal."},
	"pkg/download/usenet/priority.go:(*Client).queueLoop":                         {Class: classInProcess, Why: "Every turnWaitInterval, and at each kick, fills free transfer slots from the in-memory waiting jobs in priority order; scheduling of in-process work."},
	"pkg/download/usenet/segment.go:(*job).startCheckpoint":                       {Class: classInProcess, Why: "Every 2 s samples the job's byte rate and writes its checkpoint to scratch; progress of in-flight work."},
	"pkg/download/usenet/segment.go:(*job).startStallWatch":                       {Class: classInProcess, Why: "At a quarter of the stall timeout (at most 30 s) checks the job's last progress and fails a stalled one; watchdog on in-memory state."},
	"pkg/events/natsbus/leaders.go:(*Bus).BalanceLeaders":                         {Class: classInProcess, Why: "Samples JetStream leader placement every SampleEvery and checks every Settle/8 whether a rebalance pass is due; bus upkeep."},
	"pkg/events/natsbus/slowconsumer.go:(*Bus).sampleDropped":                     {Class: classInProcess, Why: "Every droppedSampleEvery samples each core subscription's dropped count for a gauge and lets a dropping responder leave its queue group; telemetry."},
	"pkg/events/natsbus/subscription.go:(*subscription).heartbeat":                {Class: classInProcess, Why: "Every third of the delivery's ack deadline sends InProgress while the handler runs; ack keep-alive of in-flight work."},
	"pkg/events/natsbus/subscription.go:(*subscription).reapLoop":                 {Class: classInProcess, Why: "Every reapEvery reaps lapsed in-memory deliveries of the subscription; expiry of in-memory state."},
	"pkg/events/objindex/objindex.go:(*Index).session":                            {Class: classInProcess, Why: "Every checkEvery (60 s) reads the object store's status to see if the bucket was recreated while its watch is open; bus-connection upkeep."},
	"app/intake/advisory/intake.go:(*Intake).settled":                             {Class: classInProcess, Why: "Every settleHeartbeat (10 s) extends a waiting advisory's ack deadline with InProgress while it awaits its object's pass (the architect's M1): one delivery's keep-alive, no set read."},
	"pkg/library/libfeed/deletes.go:(*deletes).loop":                              {Class: classInProcess, Why: "Every RecordEvery (10 s) writes the delete follower's low watermark to library.cursor; a position's upkeep, no set read."},
	"pkg/library/libfeed/follow.go:(*Follower).Run":                               {Class: classInProcess, Why: "Every Poll (DefaultPollInterval, 15 s) reads the change feed from its cursor, besides each store notification; a safety net for a lost notification, not a pass over the set."},
	"pkg/library/libfeed/invalidate.go:(*Invalidator).run":                        {Class: classInProcess, Why: "Retries a failed read of the kind's feed head every second, before its follow starts; a startup retry, no set read."},
	"pkg/library/libfeed/marked.go:(*markedSource).marked":                        {Class: classInProcess, Why: "Asks every second whether the marker's index is built, then reads the marked set once; a startup wait."},
	"pkg/library/query.go:(*ReadClient).waitIndex":                                {Class: classInProcess, Why: "Off the leader, asks every second whether a list's index is usable before it reads it; a wait, as for a cache's sync, no set read."},
	"pkg/library/readwrite/trim.go:TrimFeed":                                      {Class: classInProcess, Why: "Every trimInterval (10 min) deletes feed rows older than FeedRetention by one predicate delete; retention expiry of the change feed."},
	"pkg/library/readwrite/trim.go:SampleNotifyQueue":                             {Class: classInProcess, Why: "Every 30 s reads pg_notification_queue_usage() into a gauge; one scalar query, no set read."},
	"pkg/library/librelay/events.go:(*Relay).runEvents":                           {Class: classInProcess, Why: "Every Poll (DefaultPollInterval, 15 s) reads a kind's event outbox from its cursor, besides each outbox notification; a safety net for a lost notification, not a pass over the set."},
	"pkg/library/librelay/events.go:(*eventKind).position":                        {Class: classInProcess, Why: "Retries a failed read of the relay's recorded event position or the outbox's newest row every second, before its follow starts; a startup retry, no set read."},
	"pkg/library/librelay/relay.go:(*kind).position":                              {Class: classInProcess, Why: "Retries a failed read of the relay's recorded position or the kind's head every second, before its follow starts; a startup retry, no set read."},
	"pkg/obs/logging/watch.go:WatchFile":                                          {Class: classSourceScan, Source: "the mounted logging config file; a projected ConfigMap gives no change event", Why: "Every interval stats the mounted logging config file and re-reads it when its mark changes; a projected ConfigMap file gives no change event."},
	"pkg/postgres/dial.go:(*Dialer).await":                                        {Class: classInProcess, Why: "A connection the server refuses re-reads its address's file every followEvery (1 s) until it changes, for at most followFor (2 min) from the first refusal: a rotated password is in the server before the kubelet has rewritten the mounted Secret, which gives no change event. Only while a connection is being refused."},
	"pkg/inference/hold/hold.go:(*Client).Take":                                   {Class: classInProcess, Why: "A caller's hold on a served model is rewritten every Interval (30 s) while it is held, so the manager knows the caller lives; one key per hold, and none while nothing asks a model."},
	"pkg/presence/presence.go:(*Writer).Run":                                      {Class: classInProcess, Why: "Every Interval (30 s) rewrites this pod's presence key, and deletes it at stop; a heartbeat."},
	"pkg/records/recordsource/recordsource.go:(*Source).run":                      {Class: classInProcess, Why: "Every recreateCheck reads the records bucket's status to see if it was recreated while the watch is open; bus-connection upkeep."},
	"ui/library_page.go:(*Server).handleLibraryEvents":                            {Class: classInProcess, Why: "A library tab's open stream asks the data service for its manifest every libraryRecheck (30 s) though no change was seen: a date condition moves with the clock, and a change a broken watch missed is caught up. Changes themselves arrive by Watch."},
	"ui/lists_page.go:(*Server).streamFragment":                                   {Class: classInProcess, Why: "The Unmatched and Import Lists streams ask the data service for their page again every libraryRecheck (30 s) though no change was seen, and send only what changed: a root folder's or an item's change that moves a folder's hold is caught up. Changes themselves arrive by Watch."},
	"ui/artevents.go:(*Server).watchArt":                                          {Class: classInProcess, Why: "Opens an SSE stream's own watch of the artwork store again after artWatchRetry (2 s) when the watch ended; art events resume, none are replayed."},
	"ui/avatar.go:(*Server).setAvatar":                                            {Class: classInProcess, Why: "After a profile image was set on plex.tv, the upload's answer reads one PlexSharing or one PlexUser every avatarPoll (250 ms) for at most avatarWait (8 s), until the manager's pass has written the image's new address: one upload's wait, started by a person, never a standing loop."},
	"ui/library_page.go:followLibrary":                                            {Class: classInProcess, Why: "Lets a burst of a tab's Watch events settle (librarySettle, 500 ms) before the stream asks for one manifest; a debounce, the changes arrive as events."},
}

// constRequeues is every constant-period requeue, by "<file>:<enclosing
// func>:<period>".
var constRequeues = map[string]periodic{
	"app/catalog/controller/album/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                                {Class: classInProcess, Why: "Retry after the metadata work queue is full or the album's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/controller/artist/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                               {Class: classInProcess, Why: "Retry after the metadata work queue is full or the artist's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/controller/audiobook/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                            {Class: classInProcess, Why: "Retry after the metadata work queue is full or the audiobook's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/controller/author/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                               {Class: classInProcess, Why: "Retry after the metadata work queue is full or the author's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/controller/book/reconciler.go:(*Reconciler).reconcileNormal:rootFolderRequeueAfter":                      {Class: classInProcess, Why: "Retry after the book's context (author, root folder) did not resolve or no folder renders: its own unresolved state is rechecked at a fixed minute (rootFolderRequeueAfter)."},
	"app/catalog/controller/book/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                                 {Class: classInProcess, Why: "Retry after the metadata work queue is full: the refresh publish is tried again at a fixed minute (time.Minute)."},
	"app/catalog/controller/comic/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                                {Class: classInProcess, Why: "Retry after the metadata work queue is full or the comic's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/controller/itemstatus/apply.go:Requeue:ConflictRequeue":                                                  {Class: classInProcess, Why: "After a status apply met a newer object, the item is planned again from the newer cache one second on (ConflictRequeue); a retry of its own write."},
	"app/catalog/controller/metadataprovider/controller.go:(*Reconciler).Reconcile:reprobeInterval":                       {Class: classSourceScan, Source: "metadata provider health and key validity; no push exists", Why: "A provider's health is re-probed every reprobeInterval (15 min, TheIntroDB 6 h, or its throttle reset): an outage or key rotation sends no event."},
	"app/catalog/controller/metadatarefresh/refresher.go:(*Refresher).Refresh:time.Minute":                                {Class: classInProcess, Why: "Retry after the metadata work queue is full: the refresh publish is tried again at a fixed minute (time.Minute)."},
	"app/catalog/controller/movie/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                                {Class: classInProcess, Why: "Retry after the metadata work queue is full or the movie's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/controller/rootfolder/controller.go:(*Reconciler).Reconcile:recheckInterval":                             {Class: classSourceScan, Source: "root folder disk and path (statfs on the NAS mount); no change event exists", Why: "A root folder's mount and free space are re-probed every recheckInterval (5 min); NFS gives no change notification."},
	"app/catalog/controller/search/answers.go:(*Reconciler).handlePicks:pickRequeue":                                      {Class: classInProcess, Why: "A Search whose pick is still in flight looks again for the entry the pick became or the owner's refusal, every pickRequeue (5 s); there is no event for the refusal."},
	"app/catalog/controller/search/container.go:(*Reconciler).countChildren:SearchRunningTimeout":                         {Class: classInProcess, Why: "Backstop while a container Search's children are still running: each child's change reconciles it, SearchRunningTimeout (5 min) only guards a lost one."},
	"app/catalog/controller/search/reconciler.go:(*Reconciler).runQuery:noQueryResponderRequeue":                          {Class: classInProcess, Why: "Retry after nothing answered the index query RPC (index rolling or not up): asked again at a fixed noQueryResponderRequeue (15 s)."},
	"app/catalog/controller/search/reconciler.go:(*Reconciler).startSearch:SearchRunningTimeout":                          {Class: classInProcess, Why: "Backstop while a published interactive search runs: its answer is an event; SearchRunningTimeout (5 min) is the stuck-task deadline it owns."},
	"app/catalog/controller/search/reconciler.go:(*Reconciler).startSearch:queueFullRequeue":                              {Class: classInProcess, Why: "Retry after the catalog search queue is full: the publish is tried again at a fixed queueFullRequeue (1 min)."},
	"app/catalog/controller/search/series.go:(*Reconciler).reconcileSeriesSearch:plannedRequeueMax":                       {Class: classInProcess, Why: "A queued or running series search checks its stall and release state at most every plannedRequeueMax (1 min); children's events are the primary wake."},
	"app/catalog/controller/series/reconciler.go:(*Reconciler).reconcileNormal:time.Minute":                               {Class: classInProcess, Why: "Retry after the metadata work queue is full or the series's root folder is missing or unrenderable: its own pending state is re-checked at a fixed minute (time.Minute)."},
	"app/catalog/history/replay/replay.go:(*Replayer).Replay:time.Minute":                                                 {Class: classInProcess, Why: "Retry after the original subject's work queue is full: the dead-letter replay is published again at a fixed minute (time.Minute)."},
	"app/import/controller/importlist/collection/reconciler.go:(*Reconciler).Reconcile:resync":                            {Class: classSourceScan, Source: "which Plex section holds each of a list's titles (Plex's /library/all by guid); Plex sends no event when it adds one", Why: "A list's collections are kept again every resync (6 h) besides each sync, so a title that reached Plex after its list's sync joins them."},
	"app/grab/controller/downloadclient/controller.go:(*Reconciler).Reconcile:recheckInterval":                            {Class: classSourceScan, Source: "download client disk free space and its credentials Secret; no change event exists", Why: "A download client's free disk space and Secret rotation are re-read every recheckInterval (5 min); the filesystem sends no event and Secrets are not watched."},
	"app/grab/controller/downloadclient/controller.go:(*Reconciler).Reconcile:resyncRepublish":                            {Class: classInProcess, Why: "Engines have not reached the client's resyncSeq: the resync commands are republished and the engine records read again at a fixed resyncRepublish (30 s)."},
	"app/grab/controller/downloadclient/controller.go:(*Reconciler).Reconcile:time.Minute":                                {Class: classInProcess, Why: "A deleted client's engine durables still hold pinned entries: they are swept again at a fixed minute (time.Minute) until the entries drop."},
	"app/inference/controller/reconciler.go:(*Reconciler).Reconcile:pollWaking":                                           {Class: classSourceScan, Source: "why a model's pod is not ready and the node it is on (the pod's own status); the manager keeps no informer of pods", Why: "A Model that is Waking or Failed is looked at again every pollWaking (30 s): its StatefulSet's readiness wakes the reconciler, the pod's reason for not being ready does not. One named pod read through the uncached reader; nothing is requeued for a model that is Ready or Asleep."},
	"app/import/controller/importexclusion/importexclusion_controller.go:(*Reconciler).Reconcile:resyncInterval":          {Class: classInProcess, Why: "Re-asserts this one exclusion's keys in the KV index every resyncInterval (1 h) so a recreated bucket refills; reads only its own object, not the whole bucket."},
	"app/import/controller/importlist/controller.go:(*Reconciler).Reconcile:idleRecheck":                                  {Class: classInProcess, Why: "A disabled import list is looked at again every idleRecheck so a re-enable is noticed even if the watch misses it; it reads only its own object."},
	"app/import/controller/libraryscan/libraryscan_controller.go:(*Reconciler).poll:pollInterval":                         {Class: classInProcess, Why: "Progress poll of a running scan: the worker's checkpoint is re-read every pollInterval (3 s), its own checkpoint cadence; no push of progress exists."},
	"app/import/controller/libraryscan/libraryscan_controller.go:(*Reconciler).start:pollInterval":                        {Class: classInProcess, Why: "First progress poll after a scan is started: the worker's checkpoint is read every pollInterval (3 s), its own checkpoint cadence."},
	"app/import/controller/missingfile/missingfile_controller.go:(*Reconciler).Reconcile:HoldRecheck":                     {Class: classInProcess, Why: "A file held back by MassLimit (too many marked FileMissing at once) is looked at again every HoldRecheck (1 h); it reads a bounded page of the marked index."},
	"app/import/controller/rootfolderschedule/rootfolderschedule_controller.go:(*Reconciler).Reconcile:idleRecheck":       {Class: classInProcess, Why: "A root folder with no scan schedule is looked at again every idleRecheck (1 h) so a schedule added later is noticed; it reads only its own object."},
	"app/import/controller/rootfolderschedule/rootfolderschedule_controller.go:(*Reconciler).fireUnlessBusy:deferRecheck": {Class: classInProcess, Why: "A due scan tick waits for the earlier scan of the same root to settle, looked at every deferRecheck (1 min); there is no watch on LibraryScan."},
	"app/indexer/controller/indexer/controller.go:(*Reconciler).Reconcile:reprobeInterval":                                {Class: classSourceScan, Source: "indexer caps, login session and health; no push exists", Why: "An indexer's caps, session and health are re-probed every reprobeInterval (15 min) or sooner; the filtered watch does not carry them and no push exists."},
	"app/indexer/controller/indexer/controller_definition.go:(*Reconciler).proxyUnavailable:definitionRetryInterval":      {Class: classInProcess, Why: "Retry while the indexer's proxy is unavailable: the probe is tried again at a fixed definitionRetryInterval (1 min)."},
	"app/indexer/controller/indexer/controller_definition.go:(*Reconciler).reconcileDefinition:definitionRetryInterval":   {Class: classInProcess, Why: "Backstop for a missed IndexerDefinition event: a definition-backed indexer whose definition is missing is looked at every definitionRetryInterval (1 min)."},
	"app/indexer/controller/indexer/controller_definition.go:(*Reconciler).reconcileDefinition:reprobeInterval":           {Class: classSourceScan, Source: "indexer caps, login session and health; no push exists", Why: "A definition-backed indexer's caps, session and health are re-probed every reprobeInterval (15 min); no push exists."},
	"app/indexer/controller/indexerproxy/controller.go:(*Reconciler).Reconcile:recheckInterval":                           {Class: classSourceScan, Source: "indexer proxy reachability (TCP dial or small GET); no push exists", Why: "A proxy's reachability is re-probed every recheckInterval (5 min); a dead proxy sends no event, and a Secret appearing wakes nothing."},
	"app/livetv/controller/lineup/reconciler.go:(*Reconciler).Reconcile:entriesRetry":                                     {Class: classInProcess, Why: "The tuner has not fetched the provider's playlist yet: the entries are asked for again at a fixed entriesRetry (30 s)."},
	"app/remediation/items.go:(*ItemReconciler).ownerGone:itemEffectRetry":                                                {Class: classInProcess, Why: "Retry after a transient failure of an owner-gone effect: the cleanup runs again at a fixed itemEffectRetry (5 s)."},
	"app/remediation/items.go:(*ItemReconciler).staged:itemEffectRetry":                                                   {Class: classInProcess, Why: "Retry after a transient failure of an item read or effect: the pass runs again at a fixed itemEffectRetry (5 s)."},
	"app/remediation/items.go:(*ItemReconciler).staged:time.Second":                                                       {Class: classInProcess, Why: "One second on, the item is planned again from the newer object after its status set met a conflict; a retry of its own write."},
	"app/transcode/admission/pass.go:(*Ledger).Pass:admissionBackstop":                                                    {Class: classWave1, Why: "The admission pass's longest wait (1 min): it re-reads the encoders' health in clustarr-progress, which nothing watches; the ledger itself is in memory. ADR-0025 wave 2 owes the health a cursor (not this batch). The hourly ledger resync went in E5."},
}

// passTimeDues is every pass time plus a constant period in the planner
// trees (clockScanDirs), by "<file>:<enclosing func>:<expression>".
var passTimeDues = map[string]periodic{
	"app/catalog/controller/mediafile/plan_probe.go:PlanProbe:now.Add(fileMissingRetry)": {Class: classInProcess, Why: "Retry after the stat did not find the file: it is looked at again one fileMissingRetry (1 min) after that pass; a missing file is not polled otherwise."},
	"app/catalog/controller/mediafile/plan_probe.go:PlanProbe:now.Add(swapStatRetry)":    {Class: classInProcess, Why: "Retry after a finished swap whose output the stat does not show yet (stale NFS view): one swapStatRetry (15 s) later, within swapStatGrace."},
	"app/catalog/grabplan/plan.go:(*decider).grab:d.now.Add(CapacityRetry)":              {Class: classInProcess, Why: "Hold after the owner is at its grab-entry cap: the release waits and is decided again one CapacityRetry later; it follows that refusal only."},
	"app/catalog/metadatainputs/ask.go:PlanAsk:at.Add(pkgmetadata.RefreshRetry)":         {Class: classInProcess, Why: "Republish deadline of an in-flight metadata ask: one RefreshRetry after the publish the pass just made, to ask again if no answer came; settles on an answer."},
	"app/catalog/searchplan/plan.go:Decide:now.Add(RepublishEvery)":                      {Class: classInProcess, Why: "Evidence check of a search task just published: its answer is read one RepublishEvery later and the task republished if lost; follows that publish only."},
	"app/catalog/searchplan/plan.go:Decide:now.Add(time.Second)":                         {Class: classPace, Why: "Comparison, not a due: a pace slot less than a second ahead is taken now; it only tolerates the pacer's rounding."},
	"app/catalog/searchplan/season.go:(*SeasonPlan).step:now.Add(RepublishEvery)":        {Class: classInProcess, Why: "Evidence check of a season search task just published: read again one RepublishEvery later and republished if lost; follows that publish only."},
	"app/catalog/searchplan/season.go:(*SeasonPlan).step:now.Add(time.Second)":           {Class: classPace, Why: "Comparison, not a due: a pace slot less than a second ahead is taken now; it only tolerates the pacer's rounding."},
	"app/remediation/artwork/overlay.go:(*OverlayStage).Plan:now.Add(indexWait)":         {Class: classInProcess, Why: "Wait for the object index to replay after a start: the plan is retried one indexWait later until Synced; it does not recur once the index is synced."},
	"app/remediation/artwork/stage.go:(*Stage).Plan:now.Add(indexWait)":                  {Class: classInProcess, Why: "Wait for the object index to replay after a start: the plan is retried one indexWait later until Synced; it does not recur once the index is synced."},
	"app/remediation/dueloader.go:(*dueSource).tick:now.Add(dueWindow)":                  {Class: classPace, Why: "The due loader's own read of the due index: keys due within the next dueWindow, at most dueBatch, released at dueRate a second. It reads the index, not the library."},
	"app/remediation/markers/adapter.go:(*Adapter).Gather:v.Now.Add(time.Second)":        {Class: classPace, Why: "Comparison, not a due: a pacer reservation less than a second ahead is not waited on; PacedUntil is set only for a slot later than that."},
	"app/remediation/markers/adapter.go:(*Adapter).Plan:now.Add(planAskTimeout)":         {Class: classInProcess, Why: "Re-check of a segment-plan ask just published: the stream is read again one planAskTimeout later and republished only if the plan was lost; follows that ask."},
	"app/remediation/naming/adapter.go:(*Adapter).Plan:v.Now.Add(namingRetry)":           {Class: classInProcess, Why: "Retry after naming could not render yet (a lookup or transcode still pending): one namingRetry later; follows that unresolved render only."},
	"app/remediation/probe/adapter.go:(*Adapter).Gather:v.Now.Add(time.Second)":          {Class: classPace, Why: "Comparison, not a due: a low-lane pacer reservation less than a second ahead is not waited on; PacedUntil is set only for a later slot."},
	"app/remediation/shadow.go:(*shadowStart).firedTimerLocked:now.Add(time.Second)":     {Class: classInProcess, Why: "Comparison, not a due: a recorded timer within a second after now counts as fired in the start-up shadow check; one-second tolerance."},
}

// timedSweeps are the timed reads of a set whose period is computed (a due
// from a clock, not a constant), which no site key above catches: each
// named with its class and, for a wave-1 row, its replacement and phase
// (the architect, on C7).
var timedSweeps = map[string]periodic{
	"admission's task sweep (app/transcode/admission/sweep.go, taskSweepEvery 5 min)":  {Class: classInProcess, Why: "Withdraws a task no file answers for: one lookup by mfindex.UID per outstanding task, bounded by the tasks in flight, never the library."},
	"admission's start rebuild (app/transcode/admission, Rebuild at a leader's start)": {Class: classInProcess, Why: "Not timed: a leader's one read, once per start, of the window's files (the quorum Lists by phase) and the backlog's open files (mfindex.TranscodeOpen, keys from the index table, bodies one at a time); never a settled file (E5)."},
	"the backlog search's cycle (app/catalog/controller/backlogsearch, spec.interval)": {Class: classPace, Why: "One cycle an interval, granting at most PerCycle searches: a library kind's backlog is read oldest first from the backlogOldest index (Store.IndexFirstValues), so a cycle decodes only its picks, and the queues are counted from the index rows (E5, A1-20); Movies are listed from the cache by BacklogIndex."},
}

// recurringDues are the per-key dues that come back on their own, each
// phased by pkg/daily (the architect, on C5). Not ticker calls: the list
// says how many there are and how each is spread.
var recurringDues = map[string]string{
	"containers' gateway fan-out": "one a day per Series, Artist, Author and Comic: childsync's memo answers daily.After(uid, last), the first instant at hash(uid) mod 24h at least half a day on (C5)",
}

// wave1Phase is what a wave-1 row's reason must name: the phase that
// removes it, or that it is out of this batch.
const wave1Phase = `phase [A-F]|not this batch`

// waitLoops are the wait package's periodic loops.
var waitLoops = map[string]bool{
	"Until": true, "UntilWithContext": true, "JitterUntil": true, "JitterUntilWithContext": true,
	"NonSlidingUntil": true, "NonSlidingUntilWithContext": true, "Forever": true,
	"PollUntilContextCancel": true, "PollUntilContextTimeout": true, "PollImmediateUntil": true,
	"PollImmediateUntilWithContext": true, "PollUntil": true, "PollUntilWithContext": true,
	"PollInfinite": true, "PollImmediateInfinite": true, "PollInfiniteWithContext": true, "PollImmediateInfiniteWithContext": true,
}

// periodicSite is one call or expression found, keyed as its list keys it.
type periodicSite struct{ file, fn, expr string }

// funcName is a FuncDecl's name as the lists key it: "(*T).M", "T.M" or "F".
func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	t := fd.Recv.List[0].Type
	star := ""
	if s, ok := t.(*ast.StarExpr); ok {
		star, t = "*", s.X
	}
	if ix, ok := t.(*ast.IndexExpr); ok {
		t = ix.X
	}
	if ix, ok := t.(*ast.IndexListExpr); ok {
		t = ix.X
	}
	name := "?"
	if id, ok := t.(*ast.Ident); ok {
		name = id.Name
	}
	if star != "" {
		return "(*" + name + ")." + fd.Name.Name
	}
	return name + "." + fd.Name.Name
}

// sourceOf prints e as source.
func sourceOf(e ast.Expr) string {
	var b bytes.Buffer
	_ = printer.Fprint(&b, token.NewFileSet(), e)
	return b.String()
}

// eachFunc calls visit with every function body in file and its name; a
// package-level initialiser's function literals are "<init>".
func eachFunc(file *ast.File, visit func(fn string, n ast.Node)) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				visit(funcName(d), d.Body)
			}
		case *ast.GenDecl:
			visit("<init>", d)
		}
	}
}

// importNames are the local names file gives its imports, by import path.
func importNames(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, imp := range file.Imports {
		ip, _ := strconv.Unquote(imp.Path.Value)
		name := ip[strings.LastIndex(ip, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		out[ip] = name
	}
	return out
}

// tickerSites is every periodic call in files.
func tickerSites(files map[string]*ast.File) []periodicSite {
	levels := packageLevel(files)
	var out []periodicSite
	for path, file := range files {
		names := importNames(file)
		timeName, waitName := names["time"], names["k8s.io/apimachinery/pkg/util/wait"]
		pkgLevel, imports := levels[path[:strings.LastIndex(path, "/")]], importSet(file)
		eachFunc(file, func(fn string, n ast.Node) {
			found := false
			ast.Inspect(n, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.ForStmt:
					found = found || loopTimer(v.Body, timeName, pkgLevel, imports)
				case *ast.RangeStmt:
					found = found || loopTimer(v.Body, timeName, pkgLevel, imports)
				case *ast.CallExpr:
					sel, ok := v.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					x, _ := sel.X.(*ast.Ident)
					switch {
					case sel.Sel.Name == "NewTicker": // time's, or any clock's
					case sel.Sel.Name == "Tick" && x != nil && timeName != "" && x.Name == timeName:
					case waitLoops[sel.Sel.Name] && x != nil && waitName != "" && x.Name == waitName:
					default:
						return true
					}
					found = true
				}
				return true
			})
			if found {
				out = append(out, periodicSite{file: path, fn: fn})
			}
		})
	}
	return out
}

// loopTimers are the one-shot waits a loop turns into a ticker.
var loopTimers = map[string]bool{"After": true, "NewTimer": true, "AfterFunc": true, "Sleep": true}

// loopTimer reports whether body -- a for statement's -- waits a constant
// period with time.After, NewTimer, AfterFunc or Sleep, time's or a clock's
// (the architect, on C8): a ticker under another name. A computed period,
// a backoff, is not one. A function literal's own loops are its own.
func loopTimer(body *ast.BlockStmt, timeName string, pkgLevel, imports map[string]bool) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok || found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !loopTimers[sel.Sel.Name] || !clockReceiver(sel.X, timeName) {
			return true
		}
		found = constPeriod(call.Args[0], pkgLevel, imports)
		return !found
	})
	return found
}

// clockReceiver reports whether e is the time package or a clock: an
// identifier or field whose name holds "clock" (s.clock, r.Clock, clk is
// not one) -- never a time.Time, whose After compares.
func clockReceiver(e ast.Expr, timeName string) bool {
	switch v := e.(type) {
	case *ast.Ident:
		return (timeName != "" && v.Name == timeName) || strings.Contains(strings.ToLower(v.Name), "clock")
	case *ast.SelectorExpr:
		return strings.Contains(strings.ToLower(v.Sel.Name), "clock")
	case *ast.CallExpr:
		// r.clock().After(d)
		return clockReceiver(v.Fun, timeName)
	}
	return false
}

// constPeriod reports whether e is a period fixed at build time: a literal,
// a time unit, a package-level identifier of file's package, another
// package's exported name, a conversion or product of those. A local
// variable, a field, or any other call is not.
func constPeriod(e ast.Expr, pkgLevel map[string]bool, imports map[string]bool) bool {
	switch v := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.ParenExpr:
		return constPeriod(v.X, pkgLevel, imports)
	case *ast.Ident:
		return pkgLevel[v.Name]
	case *ast.SelectorExpr:
		x, ok := v.X.(*ast.Ident)
		return ok && imports[x.Name]
	case *ast.BinaryExpr:
		return constPeriod(v.X, pkgLevel, imports) && constPeriod(v.Y, pkgLevel, imports)
	case *ast.CallExpr:
		// time.Duration(n): a conversion of a constant.
		if sel, ok := v.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Duration" && len(v.Args) == 1 {
			return constPeriod(v.Args[0], pkgLevel, imports)
		}
	}
	return false
}

// packageLevel is every name declared at package level (const and var) in
// the files of each directory.
func packageLevel(files map[string]*ast.File) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for path, file := range files {
		dir := path[:strings.LastIndex(path, "/")]
		if out[dir] == nil {
			out[dir] = map[string]bool{}
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || (gd.Tok != token.CONST && gd.Tok != token.VAR) {
				continue
			}
			for _, spec := range gd.Specs {
				for _, n := range spec.(*ast.ValueSpec).Names {
					out[dir][n.Name] = true
				}
			}
		}
	}
	return out
}

// importSet is the local names of file's imports.
func importSet(file *ast.File) map[string]bool {
	out := map[string]bool{}
	for _, n := range importNames(file) {
		out[n] = true
	}
	return out
}

// constRequeueSites is every RequeueAfter set from a constant period: a
// composite literal's RequeueAfter: field or an assignment to .RequeueAfter.
func constRequeueSites(files map[string]*ast.File) []periodicSite {
	levels := packageLevel(files)
	var out []periodicSite
	for path, file := range files {
		pkgLevel, imports := levels[path[:strings.LastIndex(path, "/")]], importSet(file)
		eachFunc(file, func(fn string, n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				var val ast.Expr
				switch v := n.(type) {
				case *ast.KeyValueExpr:
					if k, ok := v.Key.(*ast.Ident); ok && k.Name == "RequeueAfter" {
						val = v.Value
					}
				case *ast.AssignStmt:
					if len(v.Lhs) == 1 && len(v.Rhs) == 1 {
						if sel, ok := v.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "RequeueAfter" {
							val = v.Rhs[0]
						}
					}
				}
				if val != nil && constPeriod(val, pkgLevel, imports) {
					out = append(out, periodicSite{file: path, fn: fn, expr: sourceOf(val)})
				}
				return true
			})
		})
	}
	return out
}

// passTime reports whether e reads the pass's own moment: now, at, or a
// field named Now (v.Now, v.Now.Time, d.now).
func passTime(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name == "now" || v.Name == "at"
	case *ast.SelectorExpr:
		if v.Sel.Name == "Now" || v.Sel.Name == "now" {
			return true
		}
		return v.Sel.Name == "Time" && passTime(v.X)
	}
	return false
}

// passTimeDueSites is every <pass time>.Add(<constant period>) in files.
func passTimeDueSites(files map[string]*ast.File) []periodicSite {
	levels := packageLevel(files)
	var out []periodicSite
	for path, file := range files {
		pkgLevel, imports := levels[path[:strings.LastIndex(path, "/")]], importSet(file)
		eachFunc(file, func(fn string, n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Add" || !passTime(sel.X) || !constPeriod(call.Args[0], pkgLevel, imports) {
					return true
				}
				out = append(out, periodicSite{file: path, fn: fn, expr: sourceOf(call)})
				return true
			})
		})
	}
	return out
}

// planFiles are the production files of the planner trees the clock guard
// holds (clockScanDirs, less its test support).
func planFiles(t *testing.T) map[string]*ast.File {
	t.Helper()
	files := productionFiles(t, clockScanDirs...)
	for path := range files {
		for _, skip := range clockTestSupport {
			if strings.HasPrefix(path, skip+"/") {
				delete(files, path)
			}
		}
	}
	return files
}

// checkClosedList asserts the sites found are exactly list's keys, and that
// every row is classed and explained.
func checkClosedList(t *testing.T, what string, sites []periodicSite, key func(periodicSite) string, list map[string]periodic) {
	t.Helper()
	found := map[string]bool{}
	for _, s := range sites {
		found[key(s)] = true
	}
	var missing, gone []string
	for k := range found {
		if _, ok := list[k]; !ok {
			missing = append(missing, k)
		}
	}
	for k := range list {
		if !found[k] {
			gone = append(gone, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(gone)
	assert.Empty(t, missing, "a new %s needs a row and a reason here:\n%s", what, strings.Join(quoted(missing), "\n"))
	assert.Empty(t, gone, "a removed %s's row goes:\n%s", what, strings.Join(gone, "\n"))
	for k, p := range list {
		switch p.Class {
		case classSourceScan:
			assert.NotEmpty(t, p.Source, "%s: a source-scan names its source", k)
		case classWave1:
			assert.Regexp(t, wave1Phase, p.Why, "%s: a wave-1 row names its replacement's phase", k)
		case classPace, classInProcess:
		default:
			assert.Failf(t, "unclassed", "%s: class %q is none of source-scan, wave-1, pace, in-process", k, p.Class)
		}
		assert.NotEmpty(t, strings.TrimSpace(p.Why), "%s: why is it periodic, and what removes it", k)
	}
}

func quoted(keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = fmt.Sprintf("\t%q: {Class: \"\", Why: \"\"},", k)
	}
	return out
}

// TestEveryTickerIsListed: a new periodic loop is a reviewed line with its
// class, never a quiet sweep (C8).
func TestEveryTickerIsListed(t *testing.T) {
	files := productionFiles(t, "app", "pkg", "internal", "cmd", "ui")
	checkClosedList(t, "ticker", tickerSites(files), func(s periodicSite) string { return s.file + ":" + s.fn }, tickers)
	for k, p := range timedSweeps {
		assert.Contains(t, []string{classSourceScan, classWave1, classPace, classInProcess}, p.Class, "%s: unclassed", k)
		assert.NotEmpty(t, strings.TrimSpace(p.Why), "%s: why is it periodic, and what removes it", k)
		if p.Class == classWave1 {
			assert.Regexp(t, wave1Phase, p.Why, "%s: a wave-1 row names its replacement's phase", k)
		}
	}
}

// TestEveryConstantRequeueIsListed: a reconciler that comes back after a
// fixed period is a periodic read the ticker list cannot see (the architect,
// on C7); the resync audit (docs/claude/resync-audit-2026-12.md) records
// each one's controller, and this list its class.
func TestEveryConstantRequeueIsListed(t *testing.T) {
	files := productionFiles(t, "app", "pkg", "internal")
	checkClosedList(t, "constant requeue", constRequeueSites(files),
		func(s periodicSite) string { return s.file + ":" + s.fn + ":" + s.expr }, constRequeues)
}

// TestNoPlannerDueRecursOnAFixedPeriod: a due a planner or stage builds as
// its pass time plus a constant period is listed with the event or retry it
// follows; a recurring per-key due is phased by pkg/daily and listed in
// recurringDues (the architect, on C5).
func TestNoPlannerDueRecursOnAFixedPeriod(t *testing.T) {
	checkClosedList(t, "pass-time due", passTimeDueSites(planFiles(t)),
		func(s periodicSite) string { return s.file + ":" + s.fn + ":" + s.expr }, passTimeDues)
	for k, p := range passTimeDues {
		assert.NotEqual(t, classSourceScan, p.Class, "%s: a planner's due reads no external source", k)
		assert.NotEqual(t, classWave1, p.Class, "%s: a recurring due is phased by pkg/daily, not a fixed period from the pass time", k)
	}
	assert.Len(t, recurringDues, 1, "a recurring per-key due needs a row and its phasing here")
}
