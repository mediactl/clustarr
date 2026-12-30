# Databases declared to CloudNativePG (ADR-0033)

2026-12-30. The owner's four requests, in order:

1. "Design and implement a clean method to deploy the Postgresql dbs for clustarr and
   cluster-plex via cloudnative pg CRDs. The work should *not* be done in helm, but
   rather toggled to enabled in helm. On the manager's startup, or any code that seeds,
   migrates, creates sql users, etc - we should allow for cloudnative pg management as
   an alternative. The created manifests for cloudnative pg should also include the
   ability to set existing helm items like `postgresql.cnpg.io/v1/Cluster` but should
   allow database role, database creation, extension installation, etc via cnpg CRDs"
2. "Also implement a strategy that uses the existing cnpg CRDs if present - and if the
   DB or DB role was created without cnpg CRDs - we should manage those with CRDs
   *without* data loss"
3. "Also ensure that we move from running postgresql for the db schema directly from
   the go startup code to the following when cnpg mode is enabled" (CloudNativePG's
   `cluster-example-initdb-sql-refs`: `bootstrap.initdb.postInitApplicationSQLRefs`)
4. "Also reference the following for enabling extensions" (a `Database` with
   `extensions: [{name: bloom, ensure: present}]`)

## 1. The switch

| Value | Off (default) | On |
| --- | --- | --- |
| `postgres.cnpg.enabled` | the chart renders the library store's `Cluster` and the filers' `Database` | the chart renders a declaration; the manager's pod applies it |
| `cluster-plex.postgres.cnpg.enabled` | the chart renders Plex's `Cluster`; cluster-plex makes its schemas and extensions | clustarr's manager declares Plex's `Cluster` and `Database`; cluster-plex waits for them |

Each is independent. Off, the rendered manifests are what they were.

## 2. The declaration

One file per Cluster, in the ConfigMap `<fullname>-postgres-declaration` (keys
`postgres.yaml`, `plex-db.yaml`), read by `manager postgres declare --file`:

```yaml
cluster:            # metadata and the Cluster's spec, verbatim
roles: []           # each a DatabaseRole's spec, less its cluster
databases: []       # each a Database's spec, less its cluster (schemas, extensions)
needs: []           # what code requires: database, owner, schemas, extensions, init
secrets: []         # password Secrets to make once when absent
externalSecrets: {} # or have External Secrets make them
certManager: {}     # or have cert-manager issue the Cluster's certificates
```

`postgres.cluster` still produces the Cluster's spec; `postgres.cnpg.cluster` is laid
over it key by key for anything it has no key for. An extension is declared as
CloudNativePG's own example has it:

```yaml
postgres:
  cnpg:
    enabled: true
    databases:
    - name: reports
      owner: clustarr_ro
      extensions:
      - {name: bloom, ensure: present}
```

A *need* differs from a database spec in one way: it places only what is missing. A
schema that is there keeps its owner; an extension that is there keeps its schema. The
manager's own need (database `clustarr`, schemas `library` and `livetv`, its init SQL)
is added by the binary, not by values.

## 3. What a declare does

`Client.Declare` (`pkg/postgres/cnpg/declare.go`), in this order:

1. Validate the declaration against nothing.
2. Read what the namespace holds: the Cluster, every `Database` and `DatabaseRole` of
   it, under any name.
3. Make the password Secrets that are absent (or the External Secrets objects), and
   the certificates when cert-manager issues them.
4. Apply the init SQL ConfigMaps the declarer keeps.
5. Apply the Cluster.
6. If the Cluster was there, read PostgreSQL through the address in the Secret the
   manager's own clients use: roles with their attributes, databases with their
   owners, schemas and extensions.
7. Settle again over what was read, refuse anything that would drop, and apply the
   adoptions under the field manager `clustarr-postgres-adopted`.
8. Apply roles and databases under `clustarr-postgres`.
9. `Wait`: the primary, every role, every database, applied by the operator.

Nothing is deleted at any step. A webhook that does not answer, or a resource that is
not served yet, is retried: that is what makes a first install with the operator one
step.

## 4. Adoption

| What is there | What the declare does |
| --- | --- |
| A `Cluster`, `Database` or `DatabaseRole` object, whoever made it | applies to that object, under its name |
| A role in the Cluster's own `managed.roles` | leaves it the Cluster's; no `DatabaseRole` |
| A role in PostgreSQL with no object | a `DatabaseRole` stating every attribute the role has |
| A database in PostgreSQL with no object | a `Database` stating its owner; `databaseReclaimPolicy: retain` |
| A schema or extension a need names, already there | kept where it is, under the owner it has |
| Anything `ensure: absent` on an adopted database | refused before any write |

## 5. Init SQL

`pkg/postgres/script` records what a migration executes against a driver that holds
nothing: every read finds no rows, so the statements sent are the whole schema.
`library.Script` and `tables.Script` are that text, ending with the revision.

The declarer wraps a script it keeps in `SET ROLE "<owner>"; … RESET ROLE;`, because
the operator runs init SQL as the superuser, and puts it in
`<cluster>-<database>-init-sql`. A need may also name a ConfigMap or Secret somebody
else keeps (`init: [{configMap, key}]`), which is how Plex's schema arrives:
cluster-plex's chart ships it (from its 0.6.19), and clustarr's chart names each file
in Plex's need when the vendored subchart has them.

Rules, all from how the operator behaves (CloudNativePG 1.30.1,
`pkg/management/postgres/initdb.go`):

- A file is one batch on one session. All of it happens, or initdb fails and there is
  no Cluster.
- It runs only in the database the Cluster is initialised with
  (`bootstrap.initdb.database`), and only when that database is created.
- So refs are added only to a Cluster the declare is about to create, or kept on one
  that was created with them. Anything else gets a note and the migration.

At start, `--postgres-init-sql` (`CLUSTARR_POSTGRES_INIT_SQL`, set by the chart when
the manager declares its own Cluster) has the store and the Live TV tables look for
their own revision first and send no schema statement when it is there.

## 6. cluster-plex's half

In `github.com/mediactl/clusterplex`, chart 0.6.19:

- `postgres.cnpg.enabled` sets `CLUSTERPLEX_POSTGRES_CNPG` (`--postgres-cnpg`). The
  bootstrap then waits for schemas `<schema>`, `plex_fuzzy`, `clusterplex` and
  extensions `pg_trgm`, `unaccent`, `fuzzystrmatch`, creates none, and names what is
  missing after a minute.
- `pkg/plex/bootstrap.InitSQL` turns what the bootstrap loads into six scripts a
  server can run. The dump needs three changes to be one: each statement in a
  `DO … EXCEPTION` block (two always fail, and a batch stops at the first failure),
  the `COPY … FROM stdin` rows as an `INSERT`, and `SET ROLE` to the database's owner.
  Each script puts the session back as it found it.
- The chart renders them as `<fullname>-postgres-init-sql`. They are generated
  (`make postgres-init-sql`) and two tests hold them to the schema files.
- The revision is `clusterplex/schema-revision=<hash>` on the schema. A start under
  the switch that finds its image's revision loads nothing.

## 7. Not done, and why

- **The release index's schema** (`pkg/relindex`) is still made by the index agent:
  the manager does not link that package.
- **Grants** to the ui's and read-only roles run at every start: a role may be
  declared after the database is made.
- **cluster-plex's own tables** in `clusterplex` and the guide staging schemas are
  made where they are used.
- **The subchart pin.** clustarr's chart vendors cluster-plex 0.4.1. Plex's init SQL
  takes effect when a chart from 0.6.19 is vendored; until then Plex's first pod loads
  the schema. The newer chart also refuses this chart's `cluster-plex` defaults (three
  Plex pods with Live TV), so the bump is its own change.

## 8. As built

Commits on `main`, 2026-12-30, by subject:

- `postgres: the manager may declare its databases to CloudNativePG itself` —
  `pkg/postgres/cnpg` (declaration, settle, held, objects, declare, wait), `manager
  postgres declare|render`, the chart's declaration and Role, guards.
- `postgres: a database the manager declares is created with its schema in it` —
  `pkg/postgres/script`, `library.Script`, `tables.Script`, `Need.Init`,
  `--postgres-init-sql`.
- `postgres: a revision the server refuses does not fail a migration` — the comment
  under a savepoint (`script.MarkIn`).
- `postgres: Plex's database is created with its tables` — Plex's need names
  cluster-plex's scripts; guard `test/guards/postgres_plex_init_sql_test.go`.
- In cluster-plex: `postgres: the library database may be declared to CloudNativePG`.

Proof, and what it rests on:

| Claim | Proved by |
| --- | --- |
| A scripted database equals a migrated one, object for object | `pkg/library` and `pkg/iptv/tables` script tests, embedded Postgres |
| The rendered ConfigMap, run as the superuser, leaves the owner's objects | `internal/cli/manager` `TestTheManagersInitSQLMakesTheDatabaseItsStartMakes` |
| A manager started with init SQL sends no schema | `TestAManagerStartedWithInitSQLSendsNoSchemaToADatabaseThatHoldsIt` |
| Adoption changes nothing and refuses a drop | `pkg/postgres/cnpg` envtests against the operator's own CRDs |
| Plex's scripts equal its bootstrap's load, owners and rows included | cluster-plex `TestInitSQLLeavesWhatInitSchemaLeaves`, PostgreSQL 18 |
| A first install with the real operator: both databases come with their schema, the manager sends none | kind, 2026-12-30: `docs/claude/status.md`, "Databases declared to CloudNativePG" |
| Adoption of a Helm-made install that holds data changes no row, role, password or pod | the same kind run: dumps, per-table digests, `pg_authid` and both servers' statement logs before and after |

Going back (the switch off again) is Helm's to do and, under Helm 4, needs
`--force-conflicts`: the declarer owns the Cluster's `.spec.managed.roles`. The kind
run did it; nothing in either database changed.

Each test was falsified by reverting the line it guards: 30 mutations in clustarr, 24
in cluster-plex, and the chart conditions by hand.
