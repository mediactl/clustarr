# Providers and channels

## A provider

An `IPTVProvider` (short name `iptv`) is one account.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: acme-tv-credentials
  namespace: clustarr-system
stringData:
  username: <your username>
  password: <your password>
---
apiVersion: clustarr.io/v1alpha1
kind: IPTVProvider
metadata:
  name: acme-tv
  namespace: clustarr-system
spec:
  type: Xtream
  server: iptv.example          # a host, host:port or URL; https when no scheme is given
  credentialsRef:
    name: acme-tv-credentials
  filters:
    - name: news
      type: groupTitle
      match: "USA: NEWS"
```

| `type` | Needs | Reads |
| --- | --- | --- |
| `Xtream` (default) | `server`, `credentialsRef` | The panel's playlist, guide and account |
| `M3U` | `playlistURL` | A plain playlist. `{username}` and `{password}` in the address take the Secret's values |

| Field | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | `false` stops the provider's tuners; Plex then sees its devices gone |
| `tuners` | the account's connection limit, else `1` | How many distinct channels may stream at once |
| `refresh` | `24h` | How often the playlist, guide and account are fetched again |
| `userAgent` | `clustarr` | Sent with playlist, guide and stream requests |
| `channelNumberStart` | `1000` | Where automatic numbering begins |
| `device.friendlyName` | `Clustarr <name>` | The name Plex shows for the tuners |
| `dvr.maxChannels` | `400` | The most channels in one block |
| `dvr.single` | `false` | Put every block on one Plex DVR with one guide of the whole lineup |

### Which channels are offered

A playlist can hold tens of thousands of entries. `filters` choose the ones offered for mapping:
an entry is a candidate when any enabled filter matches it, and with no filter nothing is.

| Field | Meaning |
| --- | --- |
| `type` | `groupTitle` matches an entry's group exactly; `custom` matches `match` as part of the channel's name |
| `match` | The group title, or the name fragment |
| `include`, `exclude` | The name must contain one of these words, and none of those |
| `caseSensitive` | Match case |

An automatic [lineup](02_lineups-and-guides.md) chooses channels by rules instead, and needs no
filters.

### Streams

| Field | Default | Meaning |
| --- | --- | --- |
| `stream.buffer` | `64Mi` | Each channel's buffer. A viewer that falls a whole buffer behind is cut off |
| `stream.linger` | `10s` | Keep a channel's upstream open this long after its last viewer leaves, so flipping back is instant |
| `stream.language` | | The language declared for audio and subtitle tracks the stream leaves unnamed, which Plex would show as Unknown |
| `stream.userAgents` | | A pool of User-Agents, one per stream held at once, for a provider that limits streams per client |

### Status

```bash
kubectl -n clustarr-system get iptvproviders
```

| Column | Meaning |
| --- | --- |
| `Tuners` | The channels that may stream at once |
| `Candidates` | Playlist entries the filters or lineup admit |
| `Active` | Channels in the lineup |
| `Expires` | When the account expires, as the panel reports it |

`status.blocks` lists each block with its device id, the channel numbers it spans, and the `uri`
Plex is given.

## Channels

An `IPTVChannel` (short name `iptvch`) maps one playlist entry into the lineup. You rarely write
these by hand: the **Live TV → Channels** page creates them as you pick channels, and an
automatic lineup creates and numbers them itself.

```yaml
apiVersion: clustarr.io/v1alpha1
kind: IPTVChannel
metadata:
  name: acme-tv-news-one
  namespace: clustarr-system
spec:
  providerRef: acme-tv
  key: "t:newsone.us"           # the playlist entry's identity
  number: "1001"
  name: News One
  active: true
  epg:
    channelID: newsone.us
```

| Field | Meaning |
| --- | --- |
| `providerRef`, `key` | The provider and the playlist entry. Neither can be changed |
| `number` | The channel number Plex shows: `1001` or `5.1` |
| `active` | In the lineup or not. An inactive channel keeps its mapping for later |
| `name`, `logo`, `group` | Override what the playlist says |
| `category` | The lineup category the channel follows; unset is automatic |
| `epg.channelID` | The channel's id in the guide. Unset, the playlist's own guide id is used |
| `epg.dummy`, `epg.dummyMinutes` | Draw a placeholder guide in blocks of 30, 60, 120 or 180 minutes, for a channel no guide covers |
| `timeshiftMinutes` | Move this channel's programmes, for a feed from another time zone |
| `language` | The language declared for this channel's tracks, in place of what the stream says |

A change to a provider's credentials is best made by pointing `credentialsRef` at a new Secret
and keeping the resource: the channels, their numbers and the Plex DVRs all belong to the
provider's name.
