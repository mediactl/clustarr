# ADR-0032: Plex's server settings and libraries are clustarr resources, applied through cluster-plex's API

**Status:** Accepted, 2026-12-16 (Phase 1 being built), on the owner's request ("moving cluster-plex
configuration into clustarr CRDs ... so that we can audit all config in one place and
don't rely on untyped config map settings passed to cluster-plex"). Design:
`docs/superpowers/specs/2026-12-16-plex-configuration-resources-design.md`.

## Context

Plex's libraries, server preferences, provider URIs, compact-poster rule and Live TV
behaviour are untyped lists in cluster-plex's chart values. Changing one is a Helm
deploy that restarts every Plex pod. Two libraries (Audio Books, music) were made by
hand and are declared nowhere. Meanwhile clustarr already owns the rest of Plex's
setup as typed kinds (PlexUser, PlexSharing, PlexCollection, PlexHubLayout, the Live
TV kinds) and reaches Plex through cluster-plex's API (ADR-0027). The owner ruled on
2026-12-03 that only clustarr manages CRDs, owning each end to end.

An operator that deploys cluster-plex was considered and rejected the same week. It
would duplicate a working chart, add a layer to every deploy, need RoleBinding
rights in the manager and add heavy work to it.

## Decisions

1. **Two settings kinds in `catalog.clustarr.io`:**
   - `PlexServer`, one, named `plex`: preferences as typed fields and, in a later
     phase, compact posters and Live TV behaviour. Folders are sent as clustarr's
     paths and mapped by cluster-plex's own path mappings, which stay in Helm.
   - `PlexLibrary`, one per Plex library: title, former titles, type, projected or
     native, agent, language, RootFolder references, typed section settings.

   No free-form name/value list remains.
2. **Plex's metadata providers are derived**: the manager registers clustarr's
   provider for each type some `Clustarr` library uses. A provider PMS refuses is
   reported in status.
3. **The manager puts one whole declaration** to a new cluster-plex route,
   `/api/v1/config`, on the existing `pkg/plexpush` client. It writes both kinds'
   status from the answer. cluster-plex holds no watch on them.
4. **cluster-plex stores the declaration** on its config volume and applies it
   with its existing provisioner on the lease holder. Plex keeps the last
   declared state while the manager is down.
5. **The values path stays** for installs without clustarr (owner, 2026-12-16).
   A stored declaration replaces the values' settings keys wholesale, never key
   by key.
6. **Nothing is deleted from Plex.** An undeclared library is reported and kept.
7. **Workloads stay in Helm**: pods, pools, storage, routes, identity, and the
   Live TV switches the chart's RBAC reads.
8. **PlexCollection and PlexHubLayout move onto the same route later**, closing
   their exception, under a design of their own.

## Consequences

- One place to read and audit Plex's configuration, typed and validated at
  admission, under Terraform like the other settings kinds.
- A setting change applies within a reconcile and restarts nothing.
- Adding a Plex setting means adding a field, not a line of values.
- The manager's exceptions grow by one post. CLAUDE.md's text changes with it.
- cluster-plex carries two sources and the rule between them.
- The cutover is a paused first apply whose plan the owner reads before it
  writes.
