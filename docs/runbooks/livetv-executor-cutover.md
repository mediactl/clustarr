# Live TV cutover: the tuner leaves the manager for the executor

**Status:** run on talos on 2026-12-02 at 20:21:45Z (Helm rev 345, chart
0.6.24, images `sha-3b15561`, cluster-bootstrap 99ea819), on the owner's
"roll talos", after the three Live TV scenarios passed on kind. Written the
same day with the build (ADR-0025 part 8;
`docs/superpowers/specs/2026-12-02-livetv-executor-design.md`; the record is
`docs/claude/livetv.md`'s first section). What the run showed:

- **50 seconds from the patch to the executor ready**, with nobody watching
  (0 of 3 tuners in use). The Service's selector and the executor's pod
  appeared within 15 s; the executor waited, not ready, for its first plan
  (the plans bucket did not exist until the new manager's leader made it,
  20 s in: two "bucket not found" warnings, then the watch held); the plan
  arrived 34 s in, and the pod was ready once its render landed.
- **Plex saw no change:** thirteen blocks, the same device ids, lineup hashes
  and guide hashes as before the roll, byte for byte. `ExecutorReporting`,
  `Ready` and every other condition True.
- **Step 6 mattered:** the leader's slice (`clustarr-livetv`, 35 days old,
  ready, at the old manager's address) was still there beside the selector's
  new one, and was deleted 20 s after the patch.
- **The plan settled in six writes** over the first eleven seconds, each a
  channel's remembered Plex pairing (`PlexPrev`) coming back through the
  channels' status, and none since; the tuner rendered twice.
- **The path Plex takes:** a pod labelled as Plex's got 200 for a block's
  `discover.json` and the guide through the Service; an unlabelled pod got
  no answer (the NetworkPolicy now selects the executor). The Plex container
  has no shell or curl, so step 9 is a labelled probe pod.
- **First measurements** (kubelet, seven minutes in, nothing streaming): the
  executor 65 MiB and 2m, 6.1 CPU-seconds since its start; the manager
  212 MiB and 47m with 1.5% of its periods throttled. The plan record is
  72 KiB. The executor exports no Go runtime or process series yet, so its
  heap is not in the metrics store: add the collectors before E2 measures.

Every step that writes to the cluster needs the owner's explicit OK and an
announcement to the other sessions first.

**What changes.** Until this cutover the manager's leader held the Live TV
tuner and published itself as the `livetv` Service's endpoint. After it the
tuner runs in the Live TV executor's pod (`cmd/livetv`, one replica), which
the Service selects; the manager writes each provider's plan record and reads
the executor's status records. Nothing Plex or cluster-plex is given changes:
`status.address`, each block's `uri` and `dvr.guideURI` are the same.

**What it costs.** Every stream being watched is cut once, at the roll. Pick
an hour nobody is watching.

## The rule that matters

**The first roll is a whole chart release, never a tag edit.** A manager
image of a build with this change contains no tuner (from `6d2b7008`). Under
a chart that does not render `templates/livetv.yaml` it serves no Live TV at
all: nothing binds the tuner's port and the Service gets no endpoint. The
manager-only roll of the ADR-0025 lineage (a proxy tag edit) must not be used
for this build or any after it until the executor is deployed.

## Before

1. The chart is cut from main and carries, together: `templates/livetv.yaml`
   (the executor's Deployment, ServiceAccount, Role and RoleBinding), the
   `livetv` Service with its selector, the NetworkPolicy on the executor, the
   manager's role (it gains `watch` on endpointslices and loses the endpoint
   publisher's verbs), and the ServiceMonitor.
2. The values name three builds of **one** commit: `image.clustarr.tag`,
   `image.native.tag` and `image.livetv.tag`. The chart refuses to render with
   `image.clustarr.tag` set and `image.livetv.tag` not: the executor never
   follows the manager's image unasked. After this roll `image.livetv.tag`
   moves only when `app/livetv`, `pkg/iptv` or what they link changed.
3. Every IPTVProvider lives in the release namespace, or the executor's Role
   (get on Secrets) is granted in each namespace a provider's Secrets are in.
   On talos: `kubectl get iptvproviders -A`.
4. Note what Plex is given now, to compare after:
   `kubectl get iptvprovider -A -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.address}{" "}{range .status.blocks[*]}{.deviceID}{"="}{.lineupHash}{" "}{end}{"\n"}{end}'`.

## The roll

5. Apply the chart release. The manager's first start creates the two new
   buckets (`clustarr-livetv-plans`, `clustarr-livetv-status`).
6. **At once, delete the retired leader's EndpointSlice.** The old leader
   published a slice of its own for the Service, with no owner; nothing
   removes it, and until it is gone the Service balances Plex's requests
   between the executor and a dead address:

   ```sh
   kubectl -n <namespace> delete endpointslices \
     -l kubernetes.io/service-name=<release>-livetv,endpointslice.kubernetes.io/managed-by=manager.clustarr.io
   ```

   (The manager does not count that slice as the executor: `ExecutorReporting`
   reads only the slices Kubernetes derives from the selector.)

## After

7. One EndpointSlice for the Service, managed by
   `endpointslice-controller.k8s.io`, with the executor's ready pod:
   `kubectl -n <namespace> get endpointslices -l kubernetes.io/service-name=<release>-livetv --show-labels`.
8. Each provider reads `Ready=True` and `ExecutorReporting=True`; its
   `status.address` and each block's `deviceID` are step 4's. A block's
   `lineupHash` and `guideHash` are step 4's too unless a fetch landed
   meanwhile: the executor starts from the stored playlist, guide and render.
   A planned block is published only once the executor's render of the plan
   serves it, so `status.blocks` holds step 4's blocks until then, never an
   unserved one.
9. From a Plex pod: `GET <block uri>/discover.json` and `/lineup.json` answer,
   and a channel plays.
10. The executor's log names no refused plan (`a provider's plan is not
    applied`), and `clustarr_livetv_plans_refused_total` is absent or zero.
11. Measure the executor for its resources (the values are a first guess:
    256Mi requested, 768Mi limit, no CPU limit): its heap and CPU across a
    first render, a guide fetch and a watched stream. Lower the manager's
    memory by what the tuner took once that is known.

## The way back

Redeploy the previous chart with the previous images (a build before
`6d2b7008`): the manager holds the tuner again and its leader publishes its
slice again. The two record buckets stay and are read by nobody. No status
is lost either way: the provider's status is the manager's throughout.
