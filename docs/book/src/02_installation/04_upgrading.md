# Upgrading and removing

## Upgrading

Clustarr is pre-alpha, and an upgrade is a move from one commit of `main` to another. Three things
hold for every one of them.

**Apply the CRDs first.** Helm never manages CRDs, which is its own documented limitation. Re-apply
them before every `helm upgrade`, or a controller can start rejecting objects against a schema the
cluster has not seen yet.

```sh
git pull
helm dependency build charts/clustarr
kubectl apply --server-side -f config/crd/bases/

# After moving the image tags in values.yaml to the commit you pulled.
helm upgrade clustarr charts/clustarr -n clustarr-system -f values.yaml
```

**Pass your values with `-f`, never `--reuse-values`.** The chart's schema changes with the code,
and a reused value the new schema has retired fails the upgrade.

**Read what changed.** There are no migrations. A breaking change to a resource, a store or the
process layout ships as a cold cutover with a runbook under
[`docs/runbooks/`](https://github.com/mediactl/clustarr/tree/main/docs/runbooks). The
[status record](https://github.com/mediactl/clustarr/blob/main/docs/claude/status.md) says what
was built when.

### What an upgrade restarts

- A change of `image.clustarr.tag` rolls the manager and the ui. The manager is one replica, so
  reconciliation pauses for the moment it takes the new pod to win the lease.
- A change of `image.native.tag` rolls every agent and markers. The download engines and the
  transcode pools are the manager's to build, and it is told the image, so it rolls too and moves
  them to it.
- The Live TV executor has a tag of its own, `image.livetv.tag`, because a roll of it cuts every
  stream being watched. Move it only when Live TV's code changed. The chart refuses to render
  once `image.clustarr.tag` is set and `image.livetv.tag` is not, so the executor never follows
  the manager's image unasked.
- `image.ui.tag` deploys the ui ahead of the manager; clear it once `image.clustarr.tag` has
  caught up.

### Changing a running install

A workload's image set with `kubectl set image` is undone by the next Helm run. Make every change
through the values, so the release stays the record of what runs.

## Removing

```sh
helm uninstall clustarr -n clustarr-system
```

`helm uninstall` leaves behind what would be expensive to lose. Each of these carries
`helm.sh/resource-policy: keep`:

| Kept | Why |
| --- | --- |
| The `/data` claim, `<release>-data` | Your media |
| The release index's claim, `<release>-index` | Every release the RSS feeds collected |
| The library store's Postgres `Cluster` | The library |
| Plex's Postgres `Cluster`, with cluster-plex | Plex's library |
| `<release>-ui-art-signing-key` | The key that signs the photo URLs Plex has stored |

Delete them yourself when you mean to. The custom resources and their definitions also stay,
since Helm did not install them:

```sh
kubectl delete -f config/crd/bases/     # removes every settings resource with its definition
```

> [!NOTE]
> If the manager is down, deleting its namespace can hang on the External Metrics `APIService` it
> served. `kubectl delete apiservice v1beta1.external.metrics.k8s.io` releases it.
