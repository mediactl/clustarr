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
(`2026-12-30-recommendation-engine-design.md`). An ADR is written when the
owner accepts the approach; §9 lists what is theirs to decide. "(call)"
marks a judgement of mine.

## 1. What runs today (talos, measured 2026-12-30)

llama-swap is a proxy that starts and stops `llama-server` processes inside
its own pod. It is outside clustarr: the chart only points at its address.

| | |
| --- | --- |
| Pod | one, always running, on the GPU node (24 CPUs, 126 GiB, one Tesla T4 of 15 GB shared in four time slices) |
| Reserved all day | 32Gi of memory (request and limit), one GPU slice, up to 6 CPUs |
| Weights | a 200Gi node-local volume, 42G used by two models |
| The recommender's model | `llama-server -hf unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS --no-mmproj --lazy-mode off --threads 6 --ctx-size 32768 --jinja --temp 1.0 --top-p 0.95 --top-k 20 --min-p 0.0` |
| While loaded | 14.35 of 15.36 GB of the T4, 31.8 GB resident in host memory |
| Idle | the process is stopped after 15 minutes; the pod and its reservations stay |
| Loads | 7 in the last 72 hours, each unloaded 15 minutes later |
| A cold ask | 6.3 s, load included, with the weights still in the node's page cache |
| Speed | 408 tokens/s reading a 5,369-token prompt, 39 tokens/s writing |

A second model, `gpt-oss-20b`, is configured and was not loaded in those
72 hours.

## 2. Intent

- The same engine with the same arguments, so the same speed, started and
  stopped by clustarr.
- No pod while nothing wants the model, and a model that is awake before
  the work that needs it arrives.
- A model is one declared resource. One model to begin with, the
  recommender's.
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
| Bare pods; a failed pod is not replaced (issue 809); a rollout surges one pod, which cannot schedule on a single GPU | A Deployment with the `Recreate` strategy | |
| llama.cpp's weights go to an `emptyDir`: every cold start downloads them again | A persistent volume, as llama-swap has | The weights are tens of gigabytes |
| Nothing drains a pod before it is deleted | A model is never stopped while a hold stands | |
| Idle to zero takes about ten minutes, by the averaging window | A set delay after the last hold is let go | A reload costs seconds (§1) |

**Not taken:** prefix-hash balancing, adapters, the catalogues of resource
and cache profiles, the other five engines, its messenger. KubeAI's NATS
support is core NATS, at most once; clustarr's work queues already do that
job on JetStream.

## 4. What clustarr already has

| Existing code | What it gives this |
| --- | --- |
| `app/grab/controller/downloadclient/workload.go` | A resource that owns a workload and its volume, by server-side apply with owner references. The model host's shape |
| `app/transcode/controller/pool/` | A pure `Template` and `applyHardware` (GPU request, runtime class, affinity, tolerations) and a pure `Next` for size. The pod is rendered the same way |
| `app/autoscale` | Agents already sleep at zero replicas and wake on `clustarr_consumer_lag`. It scales and deletes Deployments; it creates none |
| `app/recommend/controller/due.go` | `Due.Note` runs at the signal (played, finished, rated, watchlisted). The turn is published after ten quiet minutes, sixty at most. That is ten minutes of notice |
| `app/dispatch` | Holding work back with a reason shown in status (`Ledger.Waiting`; the grab engines' `EngineNotReady`) |
| Live TV's plan and status records | The manager publishes what should be; a worker follows it over NATS and reads no resource |
| `pkg/llm` | The one client. It has no retry, and a turn has three deliveries: an ask against a sleeping model would spend them |

**The gap:** the manager has never created a Deployment or a Service. Its
role holds `get`, `list`, `watch` and `delete` on Deployments and `update`
on their scale. It gains `create` and `patch` on Deployments and Services
in its own namespace.

## 5. Design

### 5.1 The resource

```yaml
apiVersion: inference.clustarr.io/v1alpha1
kind: Model
metadata:
  name: recommender
spec:
  source: hf://unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS
  engine: LlamaCpp
  contextTokens: 32768
  args: ["--no-mmproj", "--lazy-mode", "off", "--threads", "6", "--jinja",
         "--temp", "1.0", "--top-p", "0.95", "--top-k", "20", "--min-p", "0.0"]
  resources:
    cpu: "6"
    memory: 32Gi
    gpus: 1
  placement:
    nodeSelector: {nvidia.com/gpu.present: "true"}
    runtimeClassName: nvidia
  cache:
    storageClassName: local-path
    size: 200Gi
  replicas: {min: 0, max: 1}
  sleepAfter: 5m
  wakeDeadline: 10m
status:
  phase: Asleep            # Asleep, Waking, Ready, Failed
  url: http://model-recommender.clustarr-system.svc:8080
  holds: 0
  readySince: null
  lastHeld: null
  conditions: []
```

A new group, `inference.clustarr.io` (call). Sampling values stay strings
in `args`, so no float enters `api/`. `spec.source` takes `hf://` and
`pvc://` at first; a gated repository's token is a Secret reference.
`replicas.max` above one is refused until something needs it.

### 5.2 What the manager makes of it

`app/inference/controller`, under one field manager, applies three objects
owned by the Model:

- **A volume claim** for the weights, mounted where `llama-server` keeps
  its cache (`LLAMA_CACHE`, `HF_HOME`). The engine downloads on its first
  start; no clustarr code fetches a model and none starts a process.
- **A Deployment** of zero or one replica, strategy `Recreate`, running
  the llama.cpp server image the chart pins:
  `llama-server --port 8080 --alias <name> -hf <repo>:<quant> --ctx-size <n>`
  and then `spec.args`. Readiness is `/health`. The start-up probe is long
  enough for a first download.
- **A Service** in front of it.

The controller alone sets the replica count. The Deployment carries no
`autoscale.clustarr.io/domain` label, so the agents' autoscaler leaves it
alone. The manager also publishes each model's state as a record
(`clustarr-models`, keyed by name: phase, address, context), so an agent
learns it over NATS and reads no resource.

### 5.3 Demand is a hold

A caller that needs the model writes a hold and keeps it fresh:
`clustarr-model-holds`, key `<model>.<holder>`, holding who and why. The
bucket expires a record after 90 s, and a holder rewrites its own every
30 s, so a caller that dies lets go by itself.

| Holder | Holds when |
| --- | --- |
| The recommend agent | For the length of a turn |
| The import agent | While an `llm` import list is being asked |
| The manager's due pass | **Ahead of work**: from two minutes before a person's turn is to be published until an agent holds it |
| The gateway (§5.7) | While a request from outside is in flight |

The manager follows the bucket. A model is wanted while any hold on it
stands.

### 5.4 Waking and sleeping

    Asleep --(a hold)--> Waking --(ready)--> Ready --(no hold for sleepAfter)--> Asleep
                           |
                           +--(wakeDeadline passes)--> Failed, with the pod's own reason

- **Waking** sets one replica. `status` and the record say `Waking`.
- **Ready** is the Deployment's readiness, which the manager watches.
- **Sleeping** sets zero replicas, only when no hold has stood for
  `sleepAfter`. Five minutes (call): a reload is seconds, and llama-swap's
  fifteen was chosen for a process that was costly to lose.
- **Failed** names what the scheduler or the container said (for example
  "Insufficient nvidia.com/gpu", or an exit code). The next hold tries
  again.
- `replicas.min: 1` keeps a model awake always; that is phase 1.

### 5.5 Callers

`pkg/inference/hold` is the whole client: `Acquire(ctx, model)` writes the
hold, waits for `Ready` up to the deadline and answers the address;
`Release` lets go. `pkg/llm` is unchanged underneath it.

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

`kubectl get models` shows phase, holds and since when. The ui's settings
gain a Models page (a spec form, like every settings kind). Metrics, named
in `docs/observability.md` when built: `clustarr_model_phase` (`model`,
`phase`), `clustarr_model_wakes_total` (`model`, `reason`: `hold`,
`foreseen`), `clustarr_model_wake_seconds`, `clustarr_model_awake_seconds_total`,
`clustarr_model_holds`. `model` is a resource's name, as `consumer` is.

## 6. The same efficiency

| | llama-swap today | Model host |
| --- | --- | --- |
| Engine and arguments | `llama-server`, the line in §1 | The same line. Speed is the engine's |
| Path of an ask | agent, llama-swap's proxy, llama-server | agent, llama-server |
| Idle | 32Gi and a GPU slice reserved; process stopped after 15 min | No pod; nothing reserved |
| A cold ask | 6.3 s (measured) | The same load, plus a pod's start (not measured; the image is on the node) |
| After a node restart | Weights read from the volume | The same |
| Weights | A 200Gi node-local volume | The same kind of volume. A new claim downloads once |
| A wake ahead of work | None; the first ask pays | The due pass's hold |

The reload is fast because the node keeps the file in its page cache after
the process ends; that is the node's doing and outlives a pod.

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
| 1 | The kind, the controller, the record. On talos, a Model with `replicas.min: 1` beside llama-swap | The same ask timed against both: tokens per second within noise |
| 2 | Holds, sleeping, `pkg/inference/hold` in the recommend and import agents, the due pass's hold | On kind with a stub engine: a turn against a sleeping model is published only when it is ready and spends one delivery; a model with a standing hold is never stopped; a model that cannot schedule fails with its reason at the deadline |
| 3 | The recommender on talos moved to the Model | A week of turns; then llama-swap is removed, on the owner's word |
| 4 | The gateway; GPU admission with the transcode pools; the comparison of §7 | Each its own note |

Failure at any phase leaves `agents.recommend.llm.url` pointing wherever it
did.

## 9. Calls the owner may want to overturn

1. **The manager may create Deployments and Services** in its namespace.
   It is a wider role than it has had.
2. **The group and kind**: `Model` in `inference.clustarr.io`.
3. **The gateway is optional and is an agent domain.** If nothing outside
   clustarr asks a model, it is never built.
4. **`gpt-oss-20b` is not carried over.** It would be a second Model if it
   is still wanted.
5. **Five minutes idle before sleeping**, against llama-swap's fifteen.
6. **The upstream llama.cpp server image** in place of the build inside
   llama-swap's image.

## 10. Not verified

- That the upstream image accepts every argument of §1's line
  (`--lazy-mode off` in particular), and that its build is as fast.
- A pod's start time on the GPU node, and so the whole cold wake.
- How the model comes to sit partly in host memory: §1's line sets no GPU
  layers, and the server made the split itself. The arguments are copied
  as they stand.
- That the page cache keeps the weights through a pod's deletion when the
  node is short of memory.
- KubeAI's behaviour was read from its source, not run.
