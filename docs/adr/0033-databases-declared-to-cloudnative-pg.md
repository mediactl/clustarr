# ADR-0033: The manager may declare its databases to CloudNativePG, and a database it declares comes with its schema

**Status:** Accepted, 2026-12-30, on the owner's requests ("Design and implement a clean
method to deploy the Postgresql dbs for clustarr and cluster-plex via cloudnative pg
CRDs. The work should *not* be done in helm, but rather toggled to enabled in helm";
"if the DB or DB role was created without cnpg CRDs - we should manage those with CRDs
*without* data loss"; "move from running postgresql for the db schema directly from the
go startup code" to CloudNativePG's `postInitApplicationSQLRefs`). Design and as-built
record: `docs/superpowers/specs/2026-12-30-postgres-declared-to-cnpg-design.md`.

## Context

The library store, the Live TV rows, the SeaweedFS filers' store and Plex's library all
live in PostgreSQL that CloudNativePG runs. The chart rendered each `Cluster`, and
everything inside one was made by whoever got there first: the Cluster's bootstrap made
the application's database and role, the manager's and cluster-plex's start made
schemas, extensions and tables with their own statements, and a Helm `lookup` kept the
filers' password across upgrades. Three things followed:

- A first install that also installs the operator took two steps, because the
  operator's webhook refuses a rendered `Cluster` until the operator is up.
- Roles, databases, schemas and extensions were declared nowhere. CloudNativePG has
  resources for them (`DatabaseRole`, `Database` with `schemas` and `extensions`), and
  none was used.
- The schema was Go that ran at every start. Nothing outside the process could see
  what a database was supposed to hold.

Doing it in Helm templates was ruled out by the owner, and for cause: a template cannot
read PostgreSQL, so it cannot adopt a role or database that is already there without
resetting it, and it cannot wait for the operator.

## Decisions

1. **A declaration, applied by the manager's binary.** With `postgres.cnpg.enabled`
   the chart renders no `postgresql.cnpg.io` object for the library store. It renders
   one ConfigMap holding a declaration (`pkg/postgres/cnpg.Declaration`): the Cluster's
   spec verbatim, roles and databases as CloudNativePG's own specs, the password
   Secrets to make, and *needs*. An init container of the manager's pod, `manager
   postgres declare`, applies it by server-side apply and waits until the operator has
   made the primary, every role and every database. Off, the chart renders what it
   always did, byte for byte.
2. **clustarr's manager declares Plex's database too**
   (`cluster-plex.postgres.cnpg.enabled`), from a second file of the same ConfigMap in
   a second init container. cluster-plex makes and reads no CloudNativePG object (owner,
   2026-12-03: only clustarr manages CRDs); under the same switch its start waits for
   the schemas and extensions and creates none.
3. **A need is what code requires of a database; a spec is what an operator states.**
   A need (database, owner, schemas, extensions, init SQL) places only what is missing.
   A spec is done to the database. The manager's own need is added by the binary, so
   the chart's values hold only an operator's choices.
4. **What is there is adopted, never remade, and nothing is ever deleted.** An object
   that already declares a role or database is the one applied to. A role or database
   PostgreSQL holds with no object gets one that states what it has: the server is read
   first, a role's attributes are written under a second field manager
   (`clustarr-postgres-adopted`) so a later apply cannot release them to their
   defaults, a schema keeps its owner and an extension its schema. Anything that would
   drop, or that cannot be read, is refused before a single write.
5. **A database the manager declares is created with its schema in it.** The schema is
   the migration itself, written down by running it against a `database/sql` driver
   that holds nothing (`pkg/postgres/script`), so there is no second copy to drift. The
   declarer keeps it in a ConfigMap (`<cluster>-<database>-init-sql`) and names it in
   the `bootstrap.initdb.postInitApplicationSQLRefs` of a Cluster it creates. Plex's
   schema is shipped by cluster-plex's chart as a ConfigMap, made from its schema files
   by its own bootstrap code, and named in Plex's need.
6. **The revision is the schema's comment.** A script ends by writing the hash of its
   statements as `COMMENT ON SCHEMA`; every migration writes it too. A manager started
   with `--postgres-init-sql` (the chart sets it for a declared Cluster) that finds its
   own revision sends no schema statement, only the grants. Any other database is
   migrated as it always was, which is the upgrade. The comment is written under a
   savepoint: a role that may not write it migrates all the same.
7. **Init SQL is never added to a Cluster that exists.** The operator runs it once,
   when it creates a database. A Cluster that was there keeps the bootstrap it was made
   with, and is told so in a note.

## Consequences

- A first install with the operator is one `helm install`.
- Turning the switch on for a running install changes no data: the Cluster, the
  databases and the roles are taken over where they stand. On talos the plan is empty
  by construction, since every object the declaration names exists with that spec.
- Turning it off again hands the Cluster back to Helm, which under Helm 4 needs
  `helm upgrade --force-conflicts`: the declarer owns `.spec.managed.roles`. Nothing
  in a database changes either way, and what a declare made is deleted by nobody.
- The manager's declaring Role may write ConfigMaps in its own namespace (the init
  SQL), beside the three CloudNativePG resources.
- Init SQL cannot upgrade a database. The migration in Go stays, and stays the only
  upgrade path; it is skipped, not removed.
- Grants to the ui's and the read-only roles are still sent at every start, since the
  roles may be declared after the database is made.
- The release index's Postgres schema (`pkg/relindex`, the index agent's) is not
  covered: the manager does not link that package.
- Proven on a kind cluster with the operator itself, a first install and the
  adoption of a Helm-made install that held data (2026-12-30): `docs/claude/status.md`,
  "Databases declared to CloudNativePG".
- talos has run it since Helm revision 902 (2026-12-30): both Clusters adopted as they
  stood, no instance restarted (`docs/claude/status.md`, "Helm revision 902").
- The External Secrets and cert-manager options for a declared database (2026-12-30)
  are built on this declaration; `docs/claude/status.md` has them.
- A password that changes is followed by clustarr's own processes with no restart
  (2026-12-30): each reads its Secret's key as a mounted file for every connection it
  opens (`pkg/postgres`, `Address` and `Dialer`). The filers and Plex are not followed.
  `docs/claude/status.md`, "A rotated password is followed with no restart".

## Alternatives considered

- **Render `Database` and `DatabaseRole` in Helm.** Rejected by the owner's ruling and
  because a template cannot read the server: adopting a role by a rendered
  `DatabaseRole` resets every attribute the manifest omits.
- **A controller in the manager that reconciles the objects continuously.** Rejected:
  the database has to be there before the manager can start at all, and a one-shot
  apply before the manager, repeated at every pod start, is the whole of what is
  needed.
- **cluster-plex declares its own database.** Rejected: it would need CloudNativePG
  RBAC and a second copy of the declaring code in a repository that manages no CRD.
- **A schema file kept beside the migrations.** Rejected: two copies of a schema
  drift. The script is recorded from the migration, and a test holds a database made
  from one to a database made by the other, object for object and owner for owner.
