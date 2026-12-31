# ADR-0035: A served language model is a clustarr resource, run by the manager and asleep until it is wanted

**Status:** Accepted, 2026-12-30, on the owner's request ("Design a llama-swap/kubeai
replacement using `substratusai/kubeai` as a reference for clustarr ... If we can host
the same thing with similar efficiency built into the clustarr ecosystem, that would be
preferred. This could even allow us to scale down to zero and then preemptively scale up
based on user history/scores/watchlist/rating hooks") and rulings ("I mostly want to
manage the models within clustarr's ui and have deep control over workload scheduling";
"Approve statefulset"; "put it under the clustarr.io group directly"). Not built. Design:
`docs/superpowers/specs/2026-12-30-model-host-design.md`.

## Context

The recommender asks a language model: Qwen4-35B-A3B, on `llama-server`, with tool
calls. llama-swap hosts it on talos, outside clustarr: one pod that stays up all day
with 32Gi and a GPU slice reserved, and starts and stops the server inside itself. The
chart only points at its address. Measured there on 2026-12-30:

- The model is larger than the node's 15 GB T4. Four arguments place it across the card
  and host memory, and of the 31.9 GB it holds in host memory 22.8 GB is the weights
  file mapped from disk. A reload takes 6.3 s because the node's page cache still has
  that file.
- It was loaded 7 times in 72 hours and stopped 15 minutes after each.
- Nothing in clustarr knows whether the model is awake, where it runs, or what else is
  using the card. The first ask after a sleep pays the load, and a turn has three
  deliveries to spend.

KubeAI (`kubeai-project/kubeai`, formerly `substratusai/kubeai`) is the reference: a
`Model` resource, a controller that owns the model's pods, and a wake from zero on
demand. Read at v0.25.1 it has faults that matter here: a wake has no deadline but the
caller's, its pods are bare and surge on a rollout, its llama.cpp path downloads the
weights again on every cold start, and every request passes through its proxy.

## Decisions

1. **A served model is a `Model`, in `clustarr.io/v1alpha1`.** It names the weights, the
   engine's arguments, the resources and GPU, where the pod may run, and when it is
   awake. It is a settings kind: made and changed in the ui, a custom resource
   underneath. One model to begin with, the recommender's; llama-swap's second model is
   not carried over.

2. **The manager runs it as a StatefulSet of one pod or none**, with a volume claim for
   the weights, both applied whole and owned by the Model, as a DownloadClient's engine
   is. The chart renders one headless Service for every model's pod. The manager's role
   does not widen. The engine is `llama-server` with the arguments that run today,
   fetching its own weights once into the claim; clustarr starts no process and fetches
   no model.

3. **Demand is a hold.** A caller that needs the model keeps a key in
   `clustarr-progress`, rewritten every 30 s and standing 90 s past its last write, as
   an agent's presence is. The manager wakes a model that is held and stops one that
   nothing has held for `sleepAfter`. It never stops a model under a standing hold.

4. **A caller is answered only when the model is ready and has counted its hold.** The
   manager publishes each model's state as a record; a caller waits on it up to
   `wakeDeadline`. A wake that misses the deadline is `Failed`, with the scheduler's or
   the container's own reason. A turn is published only when its model is ready, so no
   delivery is spent waiting.

5. **The manager wakes a model ahead of work it can foresee.** A play, a rating or a
   watchlist add already marks a person as due, and their turn follows after ten quiet
   minutes; the manager takes its own hold `wakeAhead` before that turn.

6. **Callers inside clustarr reach the model directly.** Nothing of clustarr's is in
   the path of a token. A gateway for other OpenAI clients is an optional agent domain,
   built only if something outside asks.

7. **Scheduling is the resource's.** `mode` (`Auto`, `Awake`, `Asleep`), `sleepAfter`,
   `wakeAhead` and `wakeDeadline` say when; placement, the GPU and resources say where.
   `gpu.exclusive` makes the model and the GPU transcode pool take turns on a node; it
   is a later phase and its rule is designed with it.

## Consequences

- A sleeping model reserves nothing: no pod, no 32Gi, no GPU slice.
- **Nothing reserved is nothing kept.** With no pod holding the memory, the node may
  give the page cache away, and the next wake reads the weights from disk again. It is
  slower, not a failure; phase 1 measures it. Likewise a slice another pod has taken
  fails the wake at its deadline, with that as the reason.
- A new kind, a new reconciler (`app/inference/controller`), a client
  (`pkg/inference/hold`) in the recommend and import agents, a settings page, and a
  model record on the bus. The invariants hold as they are: the manager is the only
  writer of the resource and its workload, agents see the model over NATS only, the ui
  writes spec.
- `agents.recommend.llm.url` set by hand still means an outside server, with no hold.
  Every phase leaves it pointing where it did until the owner moves it.
- llama-swap is removed on the owner's word, after a week of turns on the Model.

## Alternatives considered

- **The engine's own sleep** (`llama-server --sleep-idle-seconds` in one chart
  Deployment). It replaces llama-swap for one model with no code. The pod and its
  reservations stay, nothing in clustarr sees or schedules the model, and nothing wakes
  it ahead of work.
- **The agents' autoscaler**, scaling a chart Deployment on the recommend consumer's
  lag. The import agent's asks share a queue with every import; lag is work that has
  arrived, never work that is coming; and a caller would still need something that
  waits for ready.
- **KubeAI installed as it is.** The faults in Context, and a second controller and
  proxy beside the manager.
- **A Deployment and a Service per model.** The manager has never created either; the
  StatefulSet needs no new permission and never runs two pods for one GPU.
- **A group of its own** (`inference.clustarr.io`). The owner put it in `clustarr.io`.
