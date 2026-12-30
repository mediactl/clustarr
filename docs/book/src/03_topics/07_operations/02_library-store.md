# The library store

The items of your library are rows in a Postgres database, not custom resources: movies and
series, their episodes and files, artists and albums, authors, books and audiobooks, comics and
issues. On a large library those objects were most of what the Kubernetes API server held in
memory, which is why they moved.

Every install has the store. `kubectl get` does not reach these kinds; the web UI and SQL do.

## What the chart sets up

By default (`library.cluster: true`) the chart renders a CloudNativePG `Cluster` named
`<release>-postgres`. Every process connects to its `clustarr` database with the cluster's app
Secret, `<release>-postgres-app`, and the manager creates the `library` schema when it starts.

CloudNativePG must be running before the `Cluster` is applied; see
[Installing CloudNativePG with the chart](../../02_installation/02_helm-chart-installation.md#installing-cloudnativepg-with-the-chart).

```yaml
postgres:
  cluster:
    instances: 3
    storage:
      size: 20Gi
```

With more than one instance the cluster gets a synchronous standby, so that a failover cannot
lose a commit the manager has already acted on.

## Back it up

An etcd snapshot does not hold your library. The chart configures no backup: add one.
CloudNativePG's own `ScheduledBackup` is the natural way, against an object store of yours:

```yaml
apiVersion: postgresql.cnpg.io/v1
kind: ScheduledBackup
metadata:
  name: clustarr-library
  namespace: clustarr-system
spec:
  schedule: "0 0 3 * * *"       # six fields: seconds first
  cluster:
    name: clustarr-postgres
```

The `Cluster` needs a backup destination configured for this to run; see CloudNativePG's
documentation for your version. If the store is lost with no backup, the files on the data
volume are still there, and scanning the root folders rebuilds the items from them, without
their history.

## An outside Postgres

To use a Postgres you already run:

```yaml
library:
  cluster: false
  existingSecret: my-postgres   # a Secret holding the connection address
  secretKey: uri
```

The role needs to be able to create a schema in its database.

## Separate roles

By default every process shares the app role, and only the code keeps the web UI from writing
what the manager owns. To have the database enforce it, declare a role for the UI and a
read-only role in `postgres.cluster.managedRoles`, each with a password Secret, and name them in
`library.ui` and `library.readOnly`. The manager then grants the UI's role an item's settings
and never its status, and the read-only role (the agents', cluster-plex's, a person's) reads
alone.

## Reading it with SQL

For anything the web UI does not show, read the store directly. Each kind is a table in the
`library` schema.

```bash
kubectl -n clustarr-system exec clustarr-postgres-1 -c postgres -- \
  psql -U postgres -d clustarr -c \
  "select name, download_phase from library.movie where download_phase is not null"
```

A row has the item's `namespace` and `name`, its `body` (the object as JSON, with its `spec`),
its `status` as JSON, and a few typed columns for the things worth filtering on, such as `phase`,
`download_phase` and, on a file, `transcode_phase`.

```sql
select name, body->'spec'->>'path' as path, transcode_phase
from library.mediafile
where transcode_phase = 'Failed';
```

> [!CAUTION]
> Read only. Never repair a row with a hand `UPDATE`: the manager's ownership records live in
> the same rows, and a write around them is not safe. A repair is a change of
> settings through the web UI or a resource.
