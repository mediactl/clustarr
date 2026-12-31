# Model host: a served model as a clustarr resource, asleep until it is wanted

Design, 2026-12-30. Not built. Owner: "design a llama-swap replacement
using `substratusai/kubeai` as a reference. The code in substratusai/kubeai
should be similar to existing clustarr code for doing things like scaling
to zero. We should host models as needed - and ideally we will only need a
single model that will be ideal for the recommender ... If we can host the
same thing with similar efficiency built into the clustarr ecosystem, that
would be preferred. This could even allow us to scale down to zero and then
preemptively scale up based on user history/scores/watchlist/rating hooks."

It serves the recommender (`2026-12-16-recommender-service-design.md`) and
the engine proposed in ADR-0034
(`2026-12-30-recommendation-engine-design.md`). The owner accepted the
approach on 2026-12-30 and ADR-0035 records it; §9 holds their rulings and
what is still open. "(call)" marks a judgement of mine.

**What it is for**, in the owner's words on accepting it: "I mostly want to
manage the models within clustarr's ui and have deep control over workload
scheduling." So the settings page and the scheduling fields (§5.8, §5.9)
are the point of the build, and freeing the node while the model sleeps is
what follows from them.

**Second pass, 2026-12-30 (late).** The first draft was checked against the
running pod, the tree and KubeAI's source. Five things changed: §1's command
line had lost three arguments, the ones that place the model across the T4
and host memory (§1.1); the model's workload is a StatefulSet, which the
manager can already create, in place of a Deployment, which it cannot
(§4, §5.2); a hold is a key in `clustarr-progress`, as an agent's presence
is, since a records bucket may not expire in 90 s (§5.3); a caller is
answered only by a record that names its hold, which closes a race (§5.5);
and phase 1 runs the image that runs today (§8). §11 weighs two simpler
shapes.

## 1. What runs today (talos, measured 2026-12-30)

llama-swap is a proxy that starts and stops `llama-server` processes inside
its own pod. It is outside clustarr: the chart only points at its address.

| | |
| --- | --- |
| Pod | one, always running, on the GPU node (24 CPUs, 126 GiB, one Tesla T4 of 15 GB shared in four time slices; this pod holds the only slice taken) |
| Image | `ghcr.io/mostlygeek/llama-swap:unified-cuda-rootless-2026-12-10`; its `llama-server` reports `1.1.1-dev (build 1, commit 54eb725)` |
| Reserved all day | 32Gi of memory (request and limit), one GPU slice, up to 6 CPUs |
| Weights | a 200Gi claim on the node's NVMe, 42G used by two models (30G is this one, in two revisions) |
| The recommender's model | `llama-server -hf unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS --no-mmproj --n-gpu-layers 999 --n-cpu-moe 14 --override-tensor per_layer_token_embd=CPU --lazy-mode off --threads 6 --ctx-size 32768 --jinja --temp 1.0 --top-p 0.95 --top-k 20 --min-p 0.0` (read from the running process) |
| While loaded | 14.38 of 15.36 GB of the T4; 31.9 GB resident in host memory, of which 22.8 GB is the weights file mapped from disk and 9.0 GB is the process's own |
| Idle | the process is stopped after 15 minutes; the pod and its reservations stay |
| Loads | 7 in the last 72 hours, each unloaded 15 minutes later |
| A cold ask | 6.3 s, load included, with the weights still in the node's page cache |
| Speed | 408 tokens/s reading a 5,369-token prompt, 39 tokens/s writing |

A second model, `gpt-oss-20b`, is configured and was not loaded in those
72 hours.

### 1.1 How it fits a 15 GB card

The model is larger than the T4. Four arguments make it fit, and they are
the efficiency to carry over:

| Argument | What it does (from this build's `--help`) |
| --- | --- |
| `--n-gpu-layers 999` | Every layer goes to the GPU |
| `--n-cpu-moe 14` | The expert weights of the first 14 layers stay in host memory. Three billion of the model's 35 are active for a token, so most expert weights are idle at any moment |
| `--override-tensor per_layer_token_embd=CPU` | The per-layer token embedding table (the "engram" of the configuration's description) is kept in host memory |
| `--lazy-mode off` | That table is kept resident. `on` would read its rows from disk on demand |

So the host's share is the mapped file: the kernel's page cache holds it,
and holds it still after the process ends. That is why a reload takes six
seconds, and §6 says what happens to it when there is no pod.

`--jinja` is what gives the model its tool calls. `pkg/llm` sends tools
today (`Chat.Tools`), so it stays.

## 2. Intent

- The same engine with the same arguments, so the same speed, started and
  stopped by clustarr.
- No pod while nothing wants the model, and a model that is awake before
  the work that needs it arrives.
- A model is one declared resource, made and changed in the ui like any
  settings kind. One model to begin with, the recommender's.
- Where the model's pod runs and when it is awake are fields of that
  resource, not of a chart or a second tool.
- Every caller inside clustarr reaches the model directly. Nothing of
  clustarr's sits in the path of a token.

Not goals: a model platform for many tenants; more than one replica of a
model; adapters; engines other than llama.cpp; training.

Would make it a failure: an ask that fails because the model was asleep; a
model stopped under an ask in progress; a model that is awake all day
because something forgot to let go; weights fetched again on every start.

## 3. KubeAI as the reference

KubeAI (Apache-2.0, Go; read at `main`, 2026-12-30, release v0.25.1) is one
binary that is both a controller and an OpenAI proxy. A `Model` resource
names the weights (`hf://repo:quant`), an engine and its arguments, and
replica bounds. A request for a model with no replica raises it from zero
to one and is held, inside the proxy, until a pod is ready. A leader sums
the proxies' in-flight requests every 10 s, averages them over 10 minutes
and sets the replica count. It runs `llama-server` directly as one of its
engines.

**Taken:**

- A `Model` resource with KubeAI's vocabulary: where the weights are, the
  engine, its arguments, where it may run, the fewest and most replicas,
  how long idle before it is stopped.
- A controller that owns the model's pod and is the only thing that sets
  its replica count.
- Waking on demand, and holding the caller until the model is ready.
- `llama-server` run from its own image, fetching its own weights.

**Changed, each for a fault found in its source or its tracker:**

| KubeAI | Here | Why |
| --- | --- | --- |
| Demand is in-flight HTTP requests counted in the proxy, scraped and averaged | Demand is a **hold**: a short-lived record a caller keeps while it needs the model (§5.3) | The manager already knows the work that is queued and the work that is coming. A proxy can only know what has arrived |
| Every request passes through the proxy | clustarr's callers use the model's Service; a gateway exists only for callers outside clustarr (§5.7) | No hop, and no long streams through the control plane |
| A model that never becomes ready holds its callers for ever (issues 50, 176) | A wake has a deadline, and its failure says why (§5.4) | |
| Bare pods; a failed pod is not replaced (issue 809); a rollout surges one pod, which cannot schedule on a single GPU | A StatefulSet: the old pod is stopped before the new one starts, and a failed one is replaced | |
| llama.cpp's weights go to an `emptyDir`: every cold start downloads them again | A persistent volume, as llama-swap has | The weights are tens of gigabytes |
| Nothing drains a pod before it is deleted | A model is never stopped while a hold stands | |
| Idle to zero takes about ten minutes, by the averaging window | A set delay after the last hold is let go | A reload costs seconds (§1) |

**Not taken:** prefix-hash balancing, adapters, the catalogues of resource
and cache profiles, the other five engines, its messenger. KubeAI's NATS
support is core NATS, at most once; clustarr's work queues already do that
job on JetStream.

**Its code beside clustarr's.** The repository is `kubeai-project/kubeai`
now; `substratusai/kubeai` redirects to it.

| KubeAI | Does | clustarr's counterpart |
| --- | --- | --- |
| `api/k8s/v1.ModelSpec` | `url`, `engine`, `args`, `env`, `minReplicas`, `maxReplicas`, `scaleDownDelaySeconds` | `Model` (§5.1) |
| `internal/modelcontroller` (`calculatePodPlan`, `engine_llamacpp.go`) | Builds bare pods from the Model; `-hf` and an `emptyDir` at `LLAMA_CACHE` | `app/grab/controller/downloadclient/workload.go`: a StatefulSet and its claim, applied whole with owner references |
| `internal/modelproxy.Handler` and `modelclient.ScaleAtLeastOneReplica` | A request for a model at zero sets one replica | A hold (§5.3). The download engines' `Wake` is the same idea: a signal requeues the owner |
| `internal/loadbalancer.AwaitBestAddress` | Holds the request until a pod is ready; no limit but the caller's own | `hold.Acquire`, with the wake's deadline (§5.5) |
| `internal/modelautoscaler` | 10 s samples of in-flight requests, a 10-minute average, `ceil(average / targetRequests)` | Not needed at one replica. `app/autoscale` does that job for agents, on `clustarr_consumer_lag` |

## 4. What clustarr already has

| Existing code | What it gives this |
| --- | --- |
| `app/grab/controller/downloadclient/workload.go` | A resource that owns a StatefulSet and its volume claim, by server-side apply with owner references. The model host's shape |
| `schema.AgentPresence` in `clustarr-progress` | A key a pod rewrites every 30 s and that lapses when it stops. A hold is the same thing |
| `app/transcode/controller/pool/` | A pure `Template` and `applyHardware` (GPU request, runtime class, affinity, tolerations) and a pure `Next` for size. The pod is rendered the same way |
| `app/autoscale` | Agents already sleep at zero replicas and wake on `clustarr_consumer_lag`. It scales and deletes Deployments; it creates none |
| `app/recommend/controller/due.go` | `Due.Note` runs at the signal (played, finished, rated, watchlisted). The turn is published after ten quiet minutes, sixty at most. That is ten minutes of notice |
| `app/dispatch` | Holding work back with a reason shown in status (`Ledger.Waiting`; the grab engines' `EngineNotReady`) |
| Live TV's plan and status records | The manager publishes what should be; a worker follows it over NATS and reads no resource |
| `pkg/llm` | The one client. It has no retry, and a turn has three deliveries: an ask against a sleeping model would spend them |

**The gap is small.** The manager's role already creates and patches
StatefulSets and volume claims, for the download engines. It has never
created a Deployment (`get`, `list`, `watch`, `delete`, and `update` on
scale) or a Service (nothing). So the model is a StatefulSet, and the one
Service is the chart's (§5.2): the role does not change.

## 5. Design

### 5.1 The resource

```yaml
apiVersion: clustarr.io/v1alpha1
kind: Model
metadata:
  name: recommender
spec:
  source: hf://unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS
  engine: LlamaCpp
  contextTokens: 32768
  args: ["--no-mmproj", "--n-gpu-layers", "999", "--n-cpu-moe", "14",
         "--override-tensor", "per_layer_token_embd=CPU", "--lazy-mode", "off",
         "--threads", "6", "--jinja",
         "--temp", "1.0", "--top-p", "0.95", "--top-k", "20", "--min-p", "0.0"]
  resources:
    requests: {cpu: "1", memory: 32Gi}
    limits: {cpu: "6", memory: 32Gi}
  gpu:
    count: 1
    runtimeClassName: nvidia
    exclusive: false       # §5.9; phase 4
  placement:
    nodeSelector: {nvidia.com/gpu.present: "true"}
    tolerations: []
    priorityClassName: ""
  cache:
    storageClassName: local-path
    size: 200Gi
  mode: Auto               # Auto, Awake, Asleep
  sleepAfter: 5m
  wakeAhead: 2m
  wakeDeadline: 10m
status:
  phase: Asleep            # Asleep, Waking, Ready, Failed
  node: ""
  url: http://model-recommender-0.clustarr-models.clustarr-system.svc:8080
  holds: 0
  readySince: null
  lastHeld: null
  conditions: []
```

The group is `clustarr.io`, beside the Live TV kinds (owner, 2026-12-30:
"put it under the clustarr.io group directly"). Sampling values stay
strings in `args`, so no float enters `api/`. `spec.source` takes `hf://`
and `pvc://` at first; a gated repository's token is a Secret reference.

`spec.mode` replaces the first drafts' `replicas: {min, max}` (call): a
model has one pod or none, and what a person sets is whether it follows
demand (`Auto`), stays up (`Awake`) or stays down (`Asleep`). `gpu` is the
transcode profile's `GPUSpec` in shape. Every duration is a field, and the
chart's values give the defaults a Model that omits them takes (owner, on
the idle delay: "we can make it configurable in clustarr as well").

`resources.memory` covers the mapped weights as well as the process: under
a smaller limit the kernel drops pages of the file the model is reading
and every token waits on the disk.

### 5.2 What the manager makes of it

`app/inference/controller`, under one field manager, applies two objects
owned by the Model:

- **A volume claim** for the weights, mounted where `llama-server` keeps
  its cache (`LLAMA_CACHE`, `HF_HOME`). The engine downloads on its first
  start (30G for this model); no clustarr code fetches a model and none
  starts a process.
- **A StatefulSet** of zero or one replica, running the server image the
  chart pins:
  `llama-server --port 8080 --alias <name> -hf <repo>:<quant> --ctx-size <n>`
  and then `spec.args`. Readiness is `/health`. The start-up probe is long
  enough for a first download. A StatefulSet stops the old pod before it
  starts the new one, which is what a single GPU needs, and replaces a pod
  that fails.

The chart renders **one headless Service**, `clustarr-models`, that selects
every model's pod; each StatefulSet names it, so a model answers at
`model-<name>-0.clustarr-models.<namespace>.svc:8080` whichever Models
exist. The manager makes no Service.

The controller alone sets the replica count, in the same apply as the rest
of the StatefulSet. The agents' autoscaler follows labelled Deployments
only and leaves it alone. The manager also publishes each model's state as
a record (`clustarr-models`, keyed by name: phase, address, context, and
the holds it has counted), so an agent learns it over NATS and reads no
resource.

### 5.3 Demand is a hold

A caller that needs the model writes a hold and keeps it fresh: a key in
`clustarr-progress`, `hold.<model>.<holder>`, holding who and why. A holder
rewrites its own every 30 s and deletes it when it is done. A hold stands
for 90 s after its last write, by the time the bus stamped on that write,
so a caller that dies lets go by itself and no pod's clock is trusted.

It is telemetry beside `AgentPresence`, not a record: a records bucket may
not expire sooner than a week (`events.RecordsMinTTL`), and a hold nobody
rewrote must not last that long.

| Holder | Holds when |
| --- | --- |
| The recommend agent | For the length of a turn |
| The import agent | While an `llm` import list is being asked |
| The manager's due pass | **Ahead of work**: from two minutes before a person's turn is to be published until an agent holds it |
| The gateway (§5.7) | While a request from outside is in flight |

The manager watches those keys, so a hold wakes its model at once, and
keeps a timer for the next one to lapse. A model is wanted while any hold
on it stands.

### 5.4 Waking and sleeping

    Asleep --(a hold)--> Waking --(ready)--> Ready --(no hold for sleepAfter)--> Asleep
                           |
                           +--(wakeDeadline passes)--> Failed, with the pod's own reason

- **Waking** sets one replica. `status` and the record say `Waking`.
- **Ready** is the StatefulSet's readiness, which the manager watches.
- **Sleeping** sets zero replicas, only when no hold has stood for
  `sleepAfter`. Five minutes (call): a reload is seconds, and llama-swap's
  fifteen was chosen for a process that was costly to lose.
- **Failed** names what the scheduler or the container said (for example
  "Insufficient nvidia.com/gpu", or an exit code). The next hold tries
  again.
- `mode: Awake` keeps a model up whatever the holds; `mode: Asleep` keeps
  it down, and a hold on it is answered with that as its reason. Phase 1
  has these two only.

### 5.5 Callers

`pkg/inference/hold` is the whole client: `Acquire(ctx, model)` writes the
hold, waits up to the deadline and answers the address; `Release` lets go.
`pkg/llm` is unchanged underneath it.

**`Acquire` answers only on a model record that is `Ready` and names its
hold.** A record that says `Ready` and was written before the hold proves
nothing: the manager may be stopping the model at that moment. The manager
names a hold only after it has counted it, and it stops a model only when
it counts none, so a caller that has been named cannot lose the model
under its ask.

- **A turn is published only when its model is ready.** The due pass
  takes its hold, and publishes the turn when the model's phase is
  `Ready`; until then the person stays due and their status says why. No
  delivery is spent waiting. An agent that still finds the model gone
  answers `events.Retry`.
- **The address comes from the model.** `agents.recommend.llm.model`
  names a Model; the agent takes the address from its record. A
  `llm.url` set by hand still means an outside server, as now, with no
  hold. A PlexCollection's or an ImportList's own `url` and `model` work
  the same way.

### 5.6 Awake before the work

What makes a person due is already a hook on their history: `signals.Diff`
reports played, finished, rated, unrated, marked, wanted (a watchlist),
cleared, stopped and arrived, and `Due.Note` runs on each. The turn
follows after ten quiet minutes. The due pass holds the model from two
minutes before that, so the model is ready when the turn is published.

Under ADR-0034 the list is rebuilt at the signal with no model, and a turn
is due only when the first 25 changed. The foresight then gets sharper: no
change in the packet, no wake.

A first turn, a changed collection and the weekly turn give no notice. They
wake the model when they are decided and wait for it, as §5.5 says.

### 5.7 A gateway, for callers outside clustarr (optional)

Nothing inside clustarr needs it. For any other OpenAI client it is a new
agent domain, `gateway`, off by default: it reads `model` from the request,
acquires a hold, proxies `/v1/*` with streaming and lets go. It is KubeAI's
proxy with the deadline of §5.4. It is where a second model, if the owner
wants one, would be reached from outside.

### 5.8 What is seen

`kubectl get models` shows phase, mode, node, holds and since when.

**The ui's settings gain a Models page**, built as every settings kind is
(`docs/claude/ui.md`, settings forms):

- A row a model: its name, the phase as a badge, the node it is on, who
  holds it and why, since when it has been in that phase, and a `Failed`
  model's reason in the scheduler's or the container's own words.
- A form over the whole spec: source, context, arguments (one a line),
  resources, GPU, placement, the cache, the mode and the three durations.
  Create, edit and delete, as a spec patch or create in `ui/actions`.
- Wake and sleep by hand are the mode: `Awake` pins it up, `Asleep` stops
  it, `Auto` hands it back to the holds. The ui writes no status and keeps
  no hold of its own.
- A change that needs a new pod (arguments, resources, placement) says so
  before it is saved, and is applied when no hold stands unless the person
  asks for it now.

Metrics, named
in `docs/observability.md` when built: `clustarr_model_phase` (`model`,
`phase`), `clustarr_model_wakes_total` (`model`, `reason`: `hold`,
`foreseen`), `clustarr_model_wake_seconds`, `clustarr_model_awake_seconds_total`,
`clustarr_model_holds`. `model` is a resource's name, as `consumer` is.

### 5.9 Scheduling: where and when

**Where** is `spec.placement`, `spec.gpu` and `spec.resources`, rendered
into the pod as the transcode pools render theirs (`applyHardware`): node
selector, tolerations, runtime class, the GPU request, a priority class.
`status.node` says where it landed. Affinity rules are not taken until a
selector cannot say what is wanted.

**When** is three things a person sets and one the manager works out:

| | |
| --- | --- |
| `mode` | Follow demand, stay up, or stay down |
| `sleepAfter` | How long with no hold before it is stopped |
| `wakeAhead` | How long before a foreseen turn the manager takes its hold (§5.6). Zero turns foresight off |
| `wakeDeadline` | How long a wake may take before it is `Failed` |

**Against the other GPU work** is `spec.gpu.exclusive`, phase 4. Loaded,
this model leaves 1 GB of the T4, and the slices of a time-sliced card
share its memory. With `exclusive: true` the model and the GPU transcode
pool take turns on the node the model is placed on: while the model is
`Waking` or `Ready` the pool's admission dispatches no new GPU encode
there, and a wake waits for the encodes running there to end, inside its
deadline. With `false` both run, as today. The rule is written against the
pool's admission (`app/transcode/controller/pool`, `Next`) when that phase
is designed; this section fixes only the field and its meaning.

## 6. The same efficiency

| | llama-swap today | Model host |
| --- | --- | --- |
| Engine and arguments | `llama-server`, the line in §1 | The same binary and the same line (§8). Speed is the engine's |
| Path of an ask | agent, llama-swap's proxy, llama-server | agent, llama-server |
| Idle | 32Gi and a GPU slice reserved; process stopped after 15 min | No pod; nothing reserved |
| A cold ask | 6.3 s (measured) | The same load, plus a pod's start (not measured; the image is on the node) |
| After a node restart | Weights read from the volume | The same |
| Weights | A 200Gi node-local volume | The same kind of volume. A new claim downloads once |
| A wake ahead of work | None; the first ask pays | The due pass's hold |

**Nothing reserved is also nothing kept.** The reload is fast because the
node holds 22.8 GB of the weights in its page cache after the process
ends. Today the standing pod's 32Gi keeps that much of the node out of
other pods' hands. With no pod, the scheduler may give it away, and
whatever fills it pushes the weights out. The next wake then reads them
from the NVMe again: slower, by an amount phase 1 measures, and not a
failure, since a wake has a deadline of minutes and a foreseen wake starts
two minutes early. The node has 126 GiB and the model's pod holds the only
GPU slice taken, so this is the rare case today. The same goes for the
slice itself: a pod that is gone has no claim on it, and §5.4's `Failed`
says so when another has taken it.

**The GPU is shared.** Loaded, the model leaves 1 GB of the T4 free, so a
GPU transcode started then has nowhere to go. Today nothing knows. A model
whose waking the manager decides can be weighed in the transcode pools'
admission, which already counts GPU nodes. That is phase 4, and it is the
part llama-swap could never give.

## 7. One model for the recommender

Under ADR-0034 the model's work is one ask of about 5,400 tokens in and 650
out, under a schema, with no tools and its thinking off: 30 s on the
current model (measured once, on made-up titles). Tool calling is needed
only by Something different and the MCP tools, until that ADR's phase 4.

So the ideal model is the smallest one that nudges a packet as well as
this one does. That is a measurement, not a choice I can make from here:
record real packets, put them to two or three candidates (one of them
small enough to sit wholly in the T4), and compare time and how often the
nudged order is closer to what the person then played. Until that is done
the current model stays, and changing it is one line of a Model.

## 8. Phases

| Phase | Builds | Proven by |
| --- | --- | --- |
| 1 | The kind, the controller, the record, the Models page; modes `Awake` and `Asleep`. On talos, a Model in `Awake` beside llama-swap, **on the image llama-swap runs today** with `llama-server` as its command (the binary is on its path), so the build is the same and only the hosting differs | The same ask timed against both: tokens per second within noise. A wake timed twice: with the weights in the page cache, and after a node restart |
| 2 | `Auto`: holds, sleeping, `pkg/inference/hold` in the recommend and import agents, the due pass's hold | On kind with a stub engine: a turn against a sleeping model is published only when it is ready and spends one delivery; a model with a standing hold is never stopped; a model that cannot schedule fails with its reason at the deadline |
| 3 | The recommender on talos moved to the Model | A week of turns; then llama-swap is removed, on the owner's word |
| 4 | `gpu.exclusive` with the transcode pools; the comparison of §7; the gateway if something outside asks | Each its own note |

Failure at any phase leaves `agents.recommend.llm.url` pointing wherever it
did.

## 9. The owner's rulings, and what is open

Ruled, 2026-12-30:

1. **Build it.** "I mostly want to manage the models within clustarr's ui
   and have deep control over workload scheduling." §11's simpler shapes
   give neither.
2. **A StatefulSet behind the chart's one Service** ("Approve
   statefulset"). The manager's role does not widen.
3. **`gpt-oss-20b` is not carried over** ("We don't need it - the other
   model seems better for recommendations").
4. **Five minutes idle before sleeping, and configurable** ("That's fine,
   but we can make it configurable in clustarr as well"): `sleepAfter`,
   with `wakeAhead` and `wakeDeadline` beside it.
5. **The kind is `Model` in `clustarr.io`** ("Approve - but put it under
   the clustarr.io group directly").

Open, each a call of mine until overturned:

6. **`mode` in place of `replicas: {min, max}`** (§5.1).
7. **The gateway is optional and is an agent domain.** If nothing outside
   clustarr asks a model, it is never built.
8. **The image.** Phase 1 runs llama-swap's image for its `llama-server`,
   so nothing about the engine changes with the hosting. Moving to the
   upstream llama.cpp server image is a later change of one value, proven
   by the same timing.
9. **`gpu.exclusive` means taking turns with the GPU transcode pool**
   (§5.9), and is off until phase 4.

## 10. Not verified

- That the upstream image accepts every argument of §1's line
  (`--lazy-mode` and the tensor override in particular), and that its
  build is as fast. Phase 1 does not depend on it.
- A pod's start time on the GPU node, and so the whole cold wake.
- A wake with the weights out of the page cache, and how readily the node
  gives that cache up once no pod reserves the memory.
- That "engram" in the configuration's description means the
  `per_layer_token_embd` table. It is read from the override and from the
  help text of `--lazy-mode`, not from the model's card.
- That a pod of a StatefulSet answers at its name under a headless Service
  on talos's DNS as soon as it is ready. It is standard; it was not tried.
- KubeAI's behaviour was read from its source, not run.

## 11. Simpler shapes weighed

None was taken: the owner wants models managed in the ui and their
scheduling in clustarr's hands (§9), and none of these gives either.

**The engine's own sleep.** This build of `llama-server` has
`--sleep-idle-seconds`: it unloads the model after that long idle and
loads it on the next request. One Deployment in the chart running §1's
line with `--sleep-idle-seconds 900` does what llama-swap does for one
model, with no kind, no controller and no code. It frees the T4's memory
while idle. It does not free the 32Gi or the slice, which belong to the
pod; nothing in clustarr knows whether the model is awake; nothing wakes
it ahead of work; and the first ask pays the load, as now. It is the
honest floor: if dropping llama-swap were the whole aim, this is the
change to make. It is also a fallback the Model leaves open, since the
flag can go in `spec.args` with `mode: Awake`.

**The agents' autoscaler.** A chart Deployment of the model at zero,
labelled for `app/autoscale` and scaled on the recommend consumer's lag.
No kind and no hold; lag counts a delivered turn until it is acknowledged,
so the model would stay up through the ask. It was not taken: the import
agent's asks ride a queue shared with every import, so the model would
wake for all of them or none; the turn reaches the agent as the model
starts to wake, so the agent still needs something that waits for ready
without spending deliveries; and lag is work that has arrived, with no
way to say "in two minutes".

**KubeAI installed as it is.** §3's faults, on a path where a turn has
three deliveries: no wake deadline, weights fetched again on each cold
start, and a second proxy and controller beside the manager.
