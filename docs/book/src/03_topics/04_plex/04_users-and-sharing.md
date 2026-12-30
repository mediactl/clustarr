# Users and sharing

Who your Plex server is shared with, and what each person may see, are resources. The manager
reconciles them against plex.tv itself, with the server owner's token.

## What it needs

- The owner's Plex token, in the Secret `plex-token` under the key `token`. cluster-plex keeps
  that Secret for you; with a Plex server of your own, create it.
- The server's address. With cluster-plex it is found; otherwise set it:

```yaml
manager:
  plexUsers:
    enabled: true               # the default
    serverURL: http://plex.media.svc.cluster.local:32400
```

Without the token, every `PlexUser` reads `PlexUnavailable` and nothing is changed.

## The server's side

One `PlexSharing` (short name `pshare`) holds the defaults a new share starts with, and reports
what the server has.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexSharing
metadata:
  name: plex
  namespace: clustarr-system
spec:
  adopt: true                   # declare a PlexUser for every share that has none
  defaults:
    allowDownloads: false
    libraries: [Movies, TV Shows]
```

Its status is the place to start from on an existing server:

| Field | Holds |
| --- | --- |
| `status.server`, `status.owner` | The server shared, and the plex.tv account that owns it |
| `status.libraries` | Each library, with the content ratings found in it |
| `status.unmanaged` | The shares and pending invites no `PlexUser` declares, and members of the owner's Plex Home with no share |

`adopt: true` has the manager write a `PlexUser` for each accepted share it finds, stating the
share exactly as plex.tv holds it, so adopting changes nothing for anyone. `shareHome: true`
does the same for members of the owner's Plex Home who hold no share, giving them `defaults`.

## A person's share

A `PlexUser` (short name `puser`) is one person's share of the server.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexUser
metadata:
  name: sam
  namespace: clustarr-system
spec:
  account: sam@example.com      # a plex.tv username or email
  share:
    libraries: [Movies, TV Shows]
    allowDownloads: true
    restrictions:
      movies:
        allowRatings: [G, PG, PG-13]
      television:
        excludeLabels: [grown-ups]
  expires: "2027-06-30T00:00:00Z"
```

Creating one invites the account; the person accepts in Plex as usual.

| Field | Meaning |
| --- | --- |
| `account` | The plex.tv username or email. With `home`, the name the owner's Plex Home gives the member. Cannot be changed |
| `home` | The account is a member of the owner's Plex Home; a managed member has no username or email |
| `share.libraries` | The libraries shared, by title. Empty shares every library |
| `share.allowDownloads` | Let the person download to their devices |
| `share.allowLiveTV` | Let the person watch Live TV. plex.tv grants this to Home members only |
| `share.allowCameraUpload` | Let the person upload photos from a phone |
| `share.restrictions` | Filters per library type: `movies`, `television`, `music` |
| `expires` | When the share ends. Past it the manager removes the share and the user reads `Expired` |
| `admin` | Let the person [sign in to the web UI](../06_web-ui/01_authentication.md) with the owner's rights |

Each restriction takes `allowRatings` and `excludeRatings` (content ratings such as `G`,
`PG-13`, `TV-14`) and `allowLabels` and `excludeLabels` (Plex labels). Music is filtered by
labels only.

```bash
kubectl -n clustarr-system get plexusers
```

`State` is where the share stands on plex.tv: `Invited`, `Active`, `Expired`, `Declined`,
`Removed`, `Failed` or `Unshared`. The `Synced` condition says when plex.tv would not take
something as declared.

> [!NOTE]
> plex.tv will not let a server edit the filters of an account that has a restriction profile
> (Plex's own "Younger Kid", "Older Kid" or "Teen"). Such a user's restrictions are reported as
> not kept; change the profile in Plex Home instead.

## Invitation links

A `PlexInvite` (short name `pinv`) is a link people can join by, served by the web UI at
`/join/<code>`.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexInvite
metadata:
  name: friends
  namespace: clustarr-system
spec:
  code: friends2027             # 8 to 64 letters and digits
  maxUses: 5
  expires: "2027-01-31T00:00:00Z"
  accessDuration: 720h          # each person's share lasts 30 days
  share:
    libraries: [Movies]
```

A person who opens the link gives their Plex account and gets a `PlexUser` with the invite's
`share`, which invites them as any `PlexUser` does. The invite's uses are the users that name it
in `spec.invite`. Deleting an invite leaves the people who joined by it.

## In the web UI

The **Users** page lists the users with their state, edits a share with the libraries and
ratings offered from the server's catalog, and creates invite links.
