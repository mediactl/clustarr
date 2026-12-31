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
| 1e | **The engine in Go on yzma** (§13; owner, 2026-12-31). A spike first, then its own design | The spike: one recorded recommender turn through yzma beside `llama-server` on the same weights, by the calls made, tokens a second and memory |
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

Ruled, 2026-12-31:

- **llama.cpp is called the way yzma calls it.** "For the llama-cpp calling
  conventions and usage, we should at least borrow from
  github.com/hybridgroup/yzma or reference it as a dep"; and, of the server
  it does not have, "we build the server with go". The engine is a Go
  server of clustarr's own on yzma: §13.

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

## 12. As built: phase 1 (2026-12-31)

Owner, 2026-12-30: "Start phase 1". What stands in the tree, and where it
left this document:

- **The kind**: `api/clustarr/v1alpha1/model_types.go`. As §5.1, less what
  later phases give meaning to: `mode` is `Awake` or `Asleep` (default
  `Asleep`; `Auto` comes with the holds), and `sleepAfter`, `wakeAhead`,
  `gpu.exclusive`, `status.holds` and `status.lastHeld` are not in it yet.
  A field that does nothing is not declared.
- **`status.since`** replaces §5.1's `readySince`: when the model entered
  its phase, whichever it is. It is what the wake deadline is counted
  from and what the settings row shows.
- **`spec.sourceSecretRef`** names the Secret whose `token` key is a gated
  repository's token (the engine's `HF_TOKEN`). **`spec.cache` cannot be
  changed** once set: a claim's class cannot change and a smaller size is
  refused, so the kind refuses the edit instead of the apiserver refusing
  the apply.
- **A model's name is at most 50 characters**: its pod is
  `model-<name>-0`.
- **A Model outside the manager's namespace is refused** (`Failed`,
  reason `WrongNamespace`): the Service is the chart's, in its namespace.
- **The controller**: `app/inference/controller`, field manager
  `clustarr-model`, registered by the manager when `--model-image` is set
  (`models.enabled` in the chart). The StatefulSet's pods are managed
  `Parallel`: under the default policy a pod that never becomes ready (a
  wrong argument) is never replaced by the template that fixes it.
- **Ready is read from the apply's own answer**, not the cache: a model
  whose arguments changed is not `Ready` on the word of the pod that ran
  the old ones.
- **`Failed` keeps the pod.** In `Awake` there is nothing to give up to:
  a model past its deadline is `Failed` with the scheduler's or the
  container's reason, stays wanted, and is `Ready` when its pod is. It
  turns back to `Waking` only when its spec moves.
- **The pod's reason and node** are read from the pod by name through the
  manager's uncached reader, every 30 s while a model is `Waking` or
  `Failed`. The manager keeps no informer of pods.
- **The Service** is `<release>-models` (the chart's naming; §5.1's
  `clustarr-models` is what a release named `clustarr` gives), headless,
  selecting `app.kubernetes.io/component: model`.
- **The image is two values**: `models.image`, and `models.command` for an
  image whose entrypoint is not the engine. The engine always gets
  `--host 0.0.0.0`: `llama-server` listens on loopback by default, which
  llama-swap's proxy hid.
- **The state record** is a plain key in `clustarr-models`
  (`pkg/inference.State`): phase, reason, address, context, since. Nothing
  reads it until phase 2's `hold.Acquire`.
- **The Models settings page** (§5.8, the part phase 1 can show): a
  Settings group "Language models" with one category, Models. A row is a
  model's name, its phase as a badge, and one line: why it is not up,
  while it is waking or failed (the scheduler's or the container's own
  words), and its source otherwise. A settings row draws one line and no
  more, so the node and the time are in the markup and not on the row.
  The form is the spec: source, context, engine arguments one a line,
  mode, wake deadline, the token Secret of a gated repository (its `token`
  key), resources, GPU, placement and the cache, which is read-only on an
  edit. Waking and sleeping is the form's Mode; there is no button on the
  row yet, and the phase is as fresh as the page's last load. It reads and
  writes through the data service (`ModelService`,
  `proto/clustarr/v1/models.proto`), as every settings kind does. Seen in
  Chromium against the kind rig at 1280 and 390 wide, with a ready, an
  unschedulable and an asleep model, and the add and edit sheets.
- **No metrics yet.** §5.8's are the holds' and the wakes'; they come with
  phase 2. A wake's length is `status.since` of `Waking` to `Ready`.
- **Proved on kind** (`test/e2e/model_test.go`, with the fixtures image's
  `engine-stub` for `llama-server`): a Model set `Awake` is `Ready` at an
  address another pod connects to, running the argument line it declares;
  set `Asleep` it has no pod and keeps its claim; woken again it is
  `Ready` on that claim; deleted, its StatefulSet and claim go. This also
  settles §10's doubt about a pod's name under a headless Service.
- **Not done in phase 1**: the Model on talos beside llama-swap and the
  two timings of §8. That is a deploy, and waits for the owner's word.

## 13. Calling llama.cpp: yzma (owner, 2026-12-31)

Owner, 2026-12-31, while phase 1 was being proven: "For the llama-cpp
calling conventions and usage, we should at least borrow from
github.com/hybridgroup/yzma or reference it as a dep".

**What yzma is** (its README, its package index and its DeepWiki, read
2026-12-31; nothing of it run here):

- Go bindings to llama.cpp's C API with no cgo, over `purego` and
  JupiterRider's `ffi`: the way this tree already reaches FFmpeg (ffgo) and
  ONNX Runtime. `go.mod` holds `purego` today. Apache-2.0, parts MIT.
  v1.36.0 of 2026-12-16; a tagged release names the llama.cpp release it
  was tested against, and its tests run on each llama.cpp release.
- `pkg/llama` is `llama.h`: loading (`ModelParams` with `NGpuLayers`,
  `TensorBuftOverrides`, `UseMmap`), a context (`ContextParams` with `NCtx`,
  `NThreads`, `NThreadsBatch`), tokens, decoding, samplers, state, and
  `llama_chat_apply_template`. `pkg/mtmd` is the multimodal library.
  `pkg/loader` finds `libllama`, `libggml` and `libggml-base` under
  `YZMA_LIB`. `pkg/download` installs llama.cpp's prebuilt libraries (CUDA
  on Linux from `hybridgroup/llama-cpp-builder`) and fetches a model file
  by its address.
- **It is a library.** It has no listener and no OpenAI API, no Jinja
  template with tools, no parser of a model's tool calls or of its
  reasoning, and nothing that turns a JSON schema into a grammar. In
  llama.cpp those are the `common` and `server` C++ code, which `llama.h`
  does not export.

**What it meets in phase 1.** Nothing yet: phase 1 calls no llama.cpp. The
pod's process is `llama-server` and a caller speaks its OpenAI API
(`pkg/llm`). The controller is indifferent to the engine but for two
things, both `llama-server`'s command line: `render.go`'s `Args` and the
kind's `spec.args`. An engine of clustarr's own is another value of
`models.image` and `models.command`.

**Ruled the same day: the engine is a server of clustarr's own, in Go, on
yzma.** To "it is a library, with no server": "Correct, we build the server
with go which will make it much more flexible for our k8s project". To "no
tool-call support": "because it binds to llama.cpp's C API (chat templates +
GBNF grammar/sampling), you can build structured JSON or tool-call parsing
on top of it in Go—you just have to own the template and parser plumbing
yourself." And: "Ollama, LocalAI and Docker Model Runner are all go servers
on top of llama-cpp". yzma is a dependency, not a pattern to copy.
`llama-server` is the engine of phase 1 and the thing the new one is
measured against; it is not where this ends.

**Its shape**, as the owner set it out, with what this tree narrows:

- **One goroutine owns the context.** A `llama_context` is not safe across
  threads, so the listener's handlers check a request, tokenise it and
  queue a job with a channel for its tokens; one engine goroutine holds
  the context and a fixed set of slots (`seq_id` 0 to N-1), gives a queued
  job to a free slot, packs the slots' next tokens into one `llama_batch`
  (logits on the last token of each slot's part only), calls
  `llama_decode` once a tick, runs each slot's sampler chain, and frees a
  slot at the end of its answer or when its caller has gone.
- **A slot keeps its prompt.** It remembers the tokens it has decoded; a new
  request goes to the slot with the longest common prefix, only the tail
  that differs is removed (`llama_memory_seq_rm`) and decoding resumes
  there. A recommender turn is many steps on one growing conversation, so
  this is most of its speed.
- **An answer to a schema** is a grammar: a JSON-schema-to-GBNF translation
  in Go, given to `llama_sampler_init_grammar`. `pkg/llm`'s `Chat.Schema`
  is its caller.
- **The batch's buffers are C's.** `llama_batch_init` once at start, reused
  every tick; no Go slice that holds Go pointers crosses `purego` on the
  hot path.
- **Tools, for the families clustarr serves and no others.** This is the
  part the owner marked as the hard one, and a trap if it is general:
  `llama_chat_apply_template` runs no Jinja, and every family writes its
  calls its own way. So the engine does not try to be general: a family is
  a Go type that writes the prompt from the messages and the tools and
  reads the calls and the reasoning back out of the text, and there is one
  to start, Qwen's, the recommender's model. A Model whose weights are of
  no known family is refused with that reason, not served with a guess.
  Two things in this tree make it smaller than `llama-server`'s: `pkg/llm`
  does not stream, so a call is read from a finished answer and never from
  half of one; and the recommender's `ToolChoice` is `auto` or `none`, which a grammar
  can hold to the tools' own schemas.
- **How it is asked.** It serves the OpenAI chat route `pkg/llm` already
  speaks, so the recommender changes nothing to move. Being ours, it can
  also do what a foreign binary could not: answer on NATS as every other
  agent does, drop a model from the card and keep its pod (and with it the
  page cache §1.1 found the six-second reload rests on), count under
  `clustarr_`, and answer a hold where the model is.
- **What `--n-cpu-moe 14` and `--override-tensor` were** become fields of
  the kind, read into `ModelParams` (`NGpuLayers`, `TensorBuftOverrides`,
  `UseMmap`) and `ContextParams` (`NCtx`, `NThreads`): the layers on the
  GPU, the expert tensors kept on the CPU, the threads, memory mapping.
  `spec.args` is `llama-server`'s and goes with it.
- **The libraries** (`libllama`, `libggml`, CUDA's) come into the image the
  way FFmpeg's do, at a pinned llama.cpp release that the yzma tag names;
  never downloaded by a running pod.

**Where it goes** (a call of mine until the owner says otherwise): it is the
phase after this one, ahead of the holds, since the kind's fields and what
a hold can ask of an engine both follow from it. It opens with a spike that
settles its one real risk before anything is built on it: one recorded
recommender turn, tools and schema, run through yzma with the Qwen family
on the T4 beside `llama-server` on the same weights, compared by the calls
made, tokens a second and memory. It gets a design of its own; this
section is its brief.

**Not verified**: nothing of yzma has been run here. That it binds
`llama_memory_seq_rm` and the grammar sampler, and that its CUDA libraries
place this model as `llama-server`'s do, are the spike's first questions.

**Corrected 2026-12-31, once it was run** (§14): yzma does carry a
`template` and a `message` package; they cover less than a recommender
turn needs, and the engine's formats are this tree's own. The prompt is not
a Go type per family: the weights' own Jinja template is rendered
(`github.com/ardanlabs/jinja` v1.15.0) and the tool format is read from it.
The production model writes its calls as tags (`<function=NAME>` and
`<parameter=ARG>` inside `<tool_call>`), not JSON. Its architecture has
recurrent layers, so a slot cannot drop a tail in place and keeps
checkpoints. The spike was run on the workstation's RTX 2070, not the T4.

## 14. As built: the engine (2026-12-31)

Owner, 2026-12-31: "implement the go based llama-cpp server as specified".
Built, proven on kind; **not on talos**. ADR-0036 records the decision
(written 2026-12-31 on the owner's "Do both", after "skip adr for now").

**What stands in the tree**

- **`cmd/model`**, the seventh binary: pure Go, `/usr/bin/model`
  (`pkg/binpath`). Flags are the whole of its configuration; it holds no
  Kubernetes token and no bus connection. The listener is up before the
  weights are and answers 503 "Loading model" until they load. Exit 0
  drained, 2 retriable (the hub did not answer and nothing was kept), 3
  misconfigured (a source that is not there, weights that do not load).
- **`pkg/inference/engine`**: one goroutine owns the context. A request goes
  to the slot holding the longest prefix of its prompt; the tail that
  differs is removed, or for a recurrent model a checkpoint restored; every
  slot's next tokens go in one batch a tick.
- **`pkg/inference/llama`**: the only importer of yzma. Load options, the
  `engine.Backend` over a context, samplers (the grammar beside the chain,
  asked of the chosen token first), the weights' own sampling defaults.
- **`pkg/inference/chat`**: the wire types, the template to a prompt, the
  grammars that hold a tool call or a schema answer, and the parser of an
  answer (reasoning, content, calls). Two tool formats, read from the
  template: tags (Qwen4) and JSON in `<tool_call>` (Qwen3, Hermes). Weights
  with no template get ChatML, with a warning, and no tools.
- **`pkg/inference/grammar`** (JSON Schema to GBNF), **`pkg/inference/hub`**
  (resolve an `hf://` source, download with resume, serve what was kept
  when the hub is down) and **`pkg/inference/server`** (the routes, errors
  in OpenAI's shape, `clustarr_model_*`).
- **The kind**: `spec.args` is gone. `slots`, `threads`, `gpuLayers`,
  `cpuExpertLayers`, `cpuTensors`, `lazyLoad` replace it, in the form's
  Engine group. Production's llama-swap line maps to `cpuExpertLayers: 14`,
  `cpuTensors: ["per_layer_token_embd"]`, `lazyLoad: Off`, `threads: 6`,
  `contextTokens: 32768`, `gpuLayers` unset.
- **The manager**: `--model-command` is gone; `--model-hub-endpoint` (chart
  `models.hubEndpoint`) is every engine's `HF_ENDPOINT`. The chart's image
  is `image.model`.
- **The image**: `images/Dockerfile.model`, from scratch. llama.cpp at
  b13368, the build yzma v1.36.0 is written against, each asset pinned by
  SHA-256; move the two together. Target `model` is the CUDA 12.8 build
  with `libcudart`, `libcublas` and `libcublasLt` on amd64 (2 GB) and the
  CPU build on arm64; `model-cpu` is the CPU build on both (73 MB). This is
  the one image with the CUDA runtime in it: the NVIDIA runtime class
  mounts the driver's libraries only, which is all FFmpeg needs (ADR-0015)
  and not all llama.cpp's CUDA backend links. `jupiterrider/ffi` opens
  `libffi.so.8` before `main`, so an image without it does not print its
  version: `hack/image-checks.sh`'s `version:model` is the check.

**What was measured, and where**

- Beside upstream `llama-server` b13368, same weights, CPU, 6 threads:
  rendered prompts byte-identical for both templates (plain, tools, a tool
  call in history; Qwen4 at default, low and high effort and with
  `enable_thinking: false`); same prompt token count, same tool call, same
  cache reuse (300 of 301); answer 7.1 against 6.5 tokens a second, prompt
  26.8 against 29.3, resident memory 5357 against 5332 MiB.
- RTX 2070 (8 GB), Qwen3-4B Q4_K_M, downloaded by the engine from the live
  hub (2.5 GB in 73 s): three parallel typed calls on `auto`; after the
  tool results 307 of 486 prompt tokens reused; a schema answer with tools
  shown and none called; `required` and a named tool; two requests at once
  at about 66 tokens a second each against 75 alone. The same through the
  CUDA image's own binary and libraries, run outside a container.
- The production architecture (Qwen4 35B-A3B, IQ2_XXS, `qwen4exp`) on the
  same card with 34 layers' experts on the CPU: loads in 45 s, calls its
  tools in the tagged format, reuses its prompt through a checkpoint, 4 to
  12 tokens a second. That laptop is not the T4.
- kind (`test/e2e/model_test.go`, the CPU image, llama.cpp's 1.1 MB test
  model served by the fixtures image's `hub-stub`): a Model woken downloads
  its weights to its claim, loads them, lists itself and answers a chat;
  refuses a request with no messages with a 400; asleep keeps the claim;
  woken again asks the hub and downloads nothing; deleted, its workload
  and claim go.
- The Models form in a browser, desktop and narrow: the Engine group's
  fields, and a Model saved from it carried them in its spec.

**Where it differs from `llama-server`**

- A stream is answered whole, as its events, when the answer is done.
- A JSON-schema grammar puts an object's required properties first and its
  optional ones sorted by name; llama.cpp keeps the declared order. The
  tagged tool format keeps the declared order.
- A template is given only the variables a request names;
  `llama-server` always passes `enable_thinking: true`.
- A lazy grammar's triggers are anchored, so a `<tool_call>` written inside
  reasoning does not open it.
- Two tool formats, not llama.cpp's dozen. No `/completion`, no
  multimodal input. Embeddings came after: section 15.
- Requests being answered end when the pod is told to stop.

**Not verified**

- Anything on talos or the T4: speed, memory placement at IQ4_XS and 32k
  context, a recommender turn end to end.
- The CUDA image inside a container with the NVIDIA runtime (docker here
  has none); its binary and libraries ran on a GPU outside one.
- A tool call on kind: the test model is too small to make one.
- The tests that load real weights skip without `CLUSTARR_LLAMA_LIB` and
  `CLUSTARR_LLAMA_TEST_MODEL`; CI sets neither.

## 15. As built: embeddings (2026-12-31)

Owner, 2026-12-31, to "a `/v1/embeddings` route does not exist; the
recommendation engine's later phase asks for one": "Do both" (the route,
and ADR-0036). The ask is ADR-0034's `cards` encoder: nomic-embed-text
v1.5 on CPU, sixteen text cards a request, at an address that answers
OpenAI's embeddings route. Built, compared with upstream on a
workstation and proven on kind; **not on talos**.

**The role is the weights'.** The `Model` kind gains no field. A file whose
metadata names a pooling (`<architecture>.pooling_type` of mean, cls or
last) is an embedding model; any other writes text. The engine reads it at
load, before it makes the context, and serves one of the two routes; the
other answers 501 and says where to ask. A reranker (pooling `rank`) does
not load. An embedding Model is declared like any other: its source, and on
talos no `gpu` and `gpuLayers: 0`.

**What stands in the tree**

- **`pkg/inference/embed`**: one request has the model at a time; as many
  wait as the queue holds (64) and one more is told it is busy. A request's
  inputs are packed in their order into batches, each input a sequence of
  its own, as many as the context has sequences (`spec.slots`) and a batch
  has room for, and never one input over two batches. Each sequence's
  pooled vector is read after the decode and scaled to length one. An empty
  input, or one longer than the context, refuses the whole request before
  anything is decoded, with the input's index. `Stop` waits out the request
  being answered, which ends at its next batch, so the context is not freed
  under a decode.
- **`pkg/inference/llama`**: for an embedding model the context is made
  with embeddings on, the physical batch the size of the logical one
  (llama.cpp wants a pooled sequence whole in one), and a text's context no
  longer than the model was trained to (an encoder has no positions past
  it). `spec.contextTokens` above that is brought down to it. An encoder
  alone goes through `llama_encode`; a decoder that pools, through
  `llama_decode` with its sequences forgotten first.
- **`pkg/inference/server`**: `POST /v1/embeddings`. `input` is a text or a
  list of at most 2,048; `encoding_format` is `float` or `base64` (32-bit
  floats, low byte first, which OpenAI's clients ask for); `dimensions`,
  when sent, must be the model's own; `model` and `user` are not looked at.
  The answer is OpenAI's: `data[].embedding` by `index`, `usage` in prompt
  tokens. Counted in the same `clustarr_model_*` series: tokens as `prompt`,
  time as `queued` and `prompt`.
- **`cmd/model`**: loads, logs `serving embeddings` with the pooling and
  the dimensions, and stops the embedder before it frees the context.

**What was measured, and where**

- Beside upstream `llama-server --embedding` b13368, nomic-embed-text v1.5
  Q8_0, CPU, 6 threads, four cards in one request: the same 171 prompt
  tokens, 768 dimensions, cosine 1.000000 for each card, largest difference
  in any coordinate 2e-8.
- Sixteen cards of about 140 tokens (2,224 in all): the same token count as
  upstream, least cosine 0.99989 (the two pack their batches differently).
  4.5 to 7 s a request at 1, 4 and 16 slots against 4 to 6.5 s upstream, on
  a workstation at a load of 25: about the 0.29 s a card ADR-0034 measured,
  and no figure to choose a slot count by.
- Through the real weights (`pkg/inference/llama`'s tests, which need
  `CLUSTARR_LLAMA_TEST_EMBED_MODEL`): a paraphrase nearer than another
  subject; a text's vector the same alone, among six others across two
  batches, and afterwards; an input one token past the context refused.

- kind (`TestAnEmbeddingModelGivesVectors`, the CPU image, bge-micro-v2
  at Q4_K_M, 17.6 MB, from the fixtures image's `hub-stub`, which serves
  it as a second repository and counts each repository's requests): a
  Model declared with that source and nothing that says what it is
  downloads the weights once and is Ready; it lists itself, answers three
  texts with 384-dimension vectors of length one, a paraphrase nearer than
  another subject; the chat route is a 501; `contextTokens: 2048` is
  brought down to the 512 it was trained to, so a 600-word text is a 400,
  and the pod goes on answering; deleted, its workload and claim go. Its
  vectors are upstream's too (cosine 1.000000), mean pooling.

**Where it differs from `llama-server`**

- An input past the context is refused. llama-server refuses it too unless
  started to truncate; nothing here truncates.
- Lists of token numbers are refused; llama-server reads them as its own.
- No `/embeddings` (its older shape), no `/v1/rerank`, no `pooling: none`
  per-token vectors, no vectors from a model that writes text.

**Not verified**

- An embedding Model on talos, and nomic-embed-text through a pod: kind's
  is bge-micro-v2, nomic was run from the binary on a workstation.
- A decoder that pools (Qwen3-Embedding and its kind): the path is written
  after llama.cpp's own example and was not run.
- The recommend agent against it: its `content.embed.url` is ADR-0034's
  phase 2b, not built.
- GPU. nomic-embed was run on CPU only.

## 16. As built: holds, waking and sleeping (2026-12-31)

`mode: Auto`, the default, with `spec.sleepAfter` (5 min) and
`status.holds`, `status.lastHeld`. `pkg/inference/hold` is the caller's
side, `app/inference/controller/holds.go` the manager's. An agent asks
through `pkg/inference/ask`, which holds the model for a question and 30 s
after the last, so work that finds nothing to ask wakes nothing. **The llm
import lists use it**: a list whose model has no URL, its own or the agent's,
asks the Model of that name. `app/inference/ahead` is the manager's hold
before foreseen work, with `spec.wakeAhead` (2 min); a model that fails or
is set asleep is let go for 15 min, so a pod that fails does not keep its
GPU.

**The recommender uses both.** With `agents.recommend.llm.url` empty, its
`model` names a Model: the recommend agent holds it for a turn's questions,
and the manager's due pass (`--recommend-model`) wakes it `wakeAhead` before
a turn is due and lets it go when nobody is near.

- **A turn is published once the model answers**, so no delivery is spent on
  one that sleeps. Until then the person stays due, and what they do
  meanwhile is in the turn. Their settle needs no model and goes out at once,
  once.
- The model is asked once a pass, whoever is due. A pass that could not read
  everyone does not let it go.
- A turn whose collections all name another model or server does not wait.
  Neither does a packet's: only the agent sees whether it has a question, and
  its own hold wakes the model.

**Where it differs from §5**

- **A hold has an id of its own**, `hold.<model>.<id>`, not its holder's
  name. A caller that lets go and at once takes another would otherwise find
  its name in a `Ready` record written for the first, while the manager
  stops the model.
- **A hold stands from when the manager heard of it**, not from the bus's
  stamp, so no two clocks are compared. Only one read back at the manager's
  start is held against its stamp: the bucket keeps a dead caller's key ten
  minutes, and it must not wake a model. No Model is reconciled before that
  read is done.
- **A pod that is still stopping is not ready.** Its StatefulSet counts it
  so, and a model woken in that moment would send its caller to it.
- **A failed model is tried again when a hold stands that its last record
  did not name**; the pod has been kept, and only the deadline starts again.
- `status` keeps who and why as the message of a `Held` condition, there
  only while something holds the model.
- `clustarr_model_awake_seconds_total` is not built: `sum_over_time` of
  `clustarr_model_phase{phase="Ready"}` says it. `clustarr_model_wakes_total`
  has `hold`, `foreseen` and `mode`.

**Not built**

- §5.8's delay of a change that needs a new pod. A change of the spec, or of
  the manager's `--model-image`, restarts a model that is held, and its
  caller's ask fails.

**Checked**: unit and envtest with the real client against the real
controller, and the recommend agent's turn against a Model that sleeps; each
rule above was taken out in turn and a test failed for it. The Models page and its form in a headless browser. On kind, over the rig's
NATS (2026-12-31, `test/e2e/model_holds_test.go`): a hold wakes the real
engine, keeps it up past `sleepAfter`, and it sleeps with no pod once let go;
a person's first turn is published only when the model is Ready, after their
settle; a later turn finds its model woken `wakeAhead` before. The turns'
model is a stub behind the engine's command line. **Not verified**: on
talos, or a real language model answering a recommendation turn on kind.
