# ADR-0027 cutover: preview what the poster would send

**Status:** written with the command, 2026-12-07; not run on talos.

`manager plex preview` sends cluster-plex what the manager's Plex poster would
send at its first start in push mode, every request with `?dryRun=true`, and
prints one JSON summary. It is the rehearsal for flipping cluster-plex to
`plex.clustarr.source: push` and the manager to `manager.plexLibrary.enabled`.

It is a subcommand of the manager binary, so the pod below runs the manager's
image under the manager's ServiceAccount and environment (the library store's
address, `POD_NAMESPACE`). It is not the manager: no lease, no controller, a
client that refuses every write, a library store opened with no migration. It
builds the sync list, each file's document and each Movie's and Series' item
with the poster's own code (`plexlibrary.Poster.List`, `File`, `FirstItems`).

What it sends, in order: `POST /api/v1/library/sync?dryRun=true`; then, for each
file the answer says is needed, `PUT /api/v1/library/files/{id}?dryRun=true`;
then `PUT /api/v1/library/items?dryRun=true` for each Movie and Series (the
poster's first sight of an item sends its ratings). An answer that does not say
it was a dry run stops the run. cluster-plex answers a dry run while in `watch`
mode, which is talos today. It needs the cluster-plex build that has the dry-run
routes; against an older one the first answer lacks `"dryRun": true` and the
preview stops after the sync (an older receiver ignoring the flag would have
applied that sync, so deploy the new cluster-plex first).

## Run it

Always name the context; never switch the shared current-context.

```sh
CTX=admin@talos NS=clustarr-system
# cluster-plex's workers Service on 8080, as plexUsers reaches it (the chart's
# default: <plex name>-workers.<namespace>.svc:8080). Check the name:
kubectl --context $CTX -n $NS get svc | grep workers
PLEX_URL=http://<release>-workers.$NS.svc:8080

# A pod from the manager Deployment's own pod template (image, ServiceAccount,
# env, placement), with a new command line, no probes and fresh labels so no
# Service or PDB selects it.
kubectl --context $CTX -n $NS get deploy clustarr-manager -o json | jq --arg url "$PLEX_URL" '
  {apiVersion: "v1", kind: "Pod",
   metadata: {name: "plex-push-preview", namespace: .metadata.namespace,
              labels: {"app.kubernetes.io/name": "plex-push-preview"}},
   spec: (.spec.template.spec
     | .restartPolicy = "Never"
     | .containers |= [.[0]
         | .args = ["plex", "preview", "--plex-library-url=" + $url, "--concurrency=4"]
         | del(.livenessProbe, .readinessProbe, .startupProbe, .ports, .lifecycle)])}' \
  | kubectl --context $CTX -n $NS apply -f -

kubectl --context $CTX -n $NS wait --for=jsonpath='{.status.phase}'=Succeeded pod/plex-push-preview --timeout=30m
kubectl --context $CTX -n $NS logs plex-push-preview > preview.json     # stdout is the report
kubectl --context $CTX -n $NS delete pod plex-push-preview
```

The token is read at each request from the Secret `plex-token` (key `token`) in
the pod's namespace, the one `--plex-token-secret` names for the manager; the
manager's ServiceAccount may read it. Pass `--plex-token-secret=<name>` to
use another. The token is never logged or printed. If the pod ends `Failed`,
`logs` carries the reason (a missing Secret, a receiver that did not say it
answered a dry run, the library store unreachable); the summary is printed first
when there is one.

If cluster-plex's workers sit behind a NetworkPolicy that admits only the
manager's pods, label the pod as the policy selects rather than editing the
policy.

## Read the report

Ids only; no title, path or token.

| Field | Meaning |
| --- | --- |
| `files.listed` | files the sync listed (every file of every Movie and Series' Episodes) |
| `files.needed`, `files.current` | what cluster-plex says it needs posted, and holds as listed |
| `files.wouldDelete`, `wouldDeleteIds` | rows it would remove (up to 50 ids) |
| `files.unbuilt` | listed files with no document, by reason (`otherKind`, `movieMissing`, `episodeMissing`, `seriesMissing`, `error`) |
| `files.neededUnbuilt` | needed files that had no document to send |
| `files.posted`, `items.posted` | dry-run posts answered |
| `plans.files`, `plans.items` | distinct plans the receiver answered, as canonical JSON (sorted keys), each with a count and up to 5 example ids |
| `httpErrors` | failed requests by route (`sync`, `files`, `items`) and HTTP status; `transport` is no answer |
| `halted` | set when the sync was not answered, so no later request was sent |

Go ahead with the cutover when `wouldDelete` is the rows you expect gone (a 409
on the sync means it would remove more than half or the list was empty), the
plans are the ones you expect (a long tail of distinct plans names the files to
look at by their example ids), and `httpErrors` is empty. `files.unbuilt` is
rows Plex is told nothing of; the poster treats them the same way.
