# Authentication

The web UI has two authentication modes. The chart sets one explicitly, because the UI refuses to
start without a choice.

```yaml
ui:
  auth:
    mode: anonymous             # or plex
```

## `anonymous`

Every request is served without a login. This is the default, and it is only safe when something
in front of the UI authenticates people: an ingress or gateway with its own sign-in, a VPN, or a
network only you can reach.

## `plex`

People sign in with their Plex account, and what they may do follows from your
[Plex users](../04_plex/04_users-and-sharing.md).

| Who | May |
| --- | --- |
| The Plex server's owner | Everything |
| A `PlexUser` whose share is active and has `admin: true` | Everything |
| A `PlexUser` whose share is active and allows downloads | Read books and comics over [OPDS](02_opds.md), and nothing else |
| Anyone else | Nothing: a page naming the account that was refused |

```yaml
ui:
  auth:
    mode: plex
    plexClientID: ""            # how plex.tv knows this install; unset, clustarr-<namespace>-<release>
```

It needs the manager's [Plex user management](../04_plex/04_users-and-sharing.md#what-it-needs),
since that is where the owner and the users are known from.

### How sign-in works

The UI sends the browser to plex.tv to sign in, and is told who the account is. The Plex token it
receives is used for that one question and dropped; the UI keeps no Plex credential.

The session is a signed cookie lasting 30 days, with no store behind it. The UI asks again who
the account is every 15 minutes, so removing a `PlexUser`, or switching off its downloads, takes
effect within that time. The signing keys are in the Secret `<release>-ui-auth`, which the chart
generates once and keeps.

### What stays open

Some paths have to answer without a login, in either mode:

| Path | Why |
| --- | --- |
| `/plex/` | Plex calls the [metadata provider](../04_plex/01_metadata-provider.md) without credentials |
| `/art/` | Plex and reader apps fetch images |
| `/join/` | [Invitation links](../04_plex/04_users-and-sharing.md#invitation-links) |
| `/auth/` | The sign-in itself |
| `/healthz`, `/readyz`, static files | Probes and the app shell |

Because `/plex/` is open, a UI on a public address still exposes the catalog to anyone who knows
that path. If you publish the UI, route only what must be public and keep `/plex` on the private
side.

## App passwords

Reader apps cannot follow a browser sign-in, so under `plex` mode each account gets an app
password for OPDS. It is shown on the **Account** page (`/account`), and **Reset app password**
there makes every earlier one stop working at once.
