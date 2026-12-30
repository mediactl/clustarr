# Lineups and guides

## An automatic lineup

Choosing and numbering several hundred channels by hand is tedious, and a provider reshuffles its
playlist whenever it likes. `spec.lineup` on an `IPTVProvider` states the lineup as rules, and
the manager keeps the channels to them.

```yaml
spec:
  lineup:
    enabled: false              # a dry run: plan, and write nothing
    trim:
      - '\s*\[(1080p|720p|4K)\]'
      - '^(USA|US):\s*'
    exclude:
      - '\bWEST\b'
      - 'OVERFLOW'
    categories:
      - name: News
        base: 1000
        groups: ['USA: NEWS']
      - name: Sports
        base: 2000
        groups: ['USA: SPORTS']
        exclude: ['PPV']
      - name: Movies
        base: 3000
        names: ['^HBO', '^SHOWTIME', '^STARZ']
```

| Field | Meaning |
| --- | --- |
| `trim` | Prefixes and patterns removed from playlist names before they are matched and shown |
| `exclude` | Patterns for entries left out altogether, matched against the name or the group |
| `categories[].name` | The category. Several rules may share a name |
| `categories[].base` | The number the category's channels begin after. Unique, and required on one rule of each name |
| `categories[].groups` | Playlist groups the rule takes |
| `categories[].names` | Channel-name patterns the rule takes |
| `categories[].exclude` | Patterns that stop the rule taking an entry |

An entry goes to the first rule that takes it. Within a category the channels are numbered
alphabetically from its base, and each category becomes one block, so one Plex DVR.

### Review it before it writes

1. Set `spec.lineup` with `enabled: false`. Nothing is written to any channel.
2. Read the plan on the **Live TV → Channels** page: each entry's category, number, the rule
   that took it, duplicates and guide source.
3. Edit the rules until it reads right.
4. Set `enabled: true`. The manager creates, numbers and retires the channels from then on.

A complete worked example, with the trims and exclusions a real playlist needs, is
[docs/examples/iptvprovider-lineup.yaml](https://github.com/mediactl/clustarr/blob/main/docs/examples/iptvprovider-lineup.yaml).

## Guides

A channel's programmes come from an XMLTV guide, matched to the channel by its guide id.

| Field | Source |
| --- | --- |
| nothing | The panel's own guide (`xmltv.php`) |
| `guideURL` | An XMLTV guide fetched instead of the panel's. `{username}` and `{password}` in it take the Secret's values |
| `extraGuideURLs` | Further XMLTV guides fetched beside it, plain or gzipped, for channels the first does not cover |
| `guideSources.plex` | Plex's own programme grids, for the channels paired with stations |

```yaml
spec:
  guideURL: https://guides.example/us.xml.gz
  extraGuideURLs:
    - https://guides.example/gb.xml.gz
```

A channel with no programmes in any guide can be given a placeholder with `epg.dummy`, so that
it still has a row in Plex.

### Plex's own guide data

`guideSources.plex` adds programmes from Plex's cloud lineups, which carry artwork and episode
detail most XMLTV guides lack. They are fetched with a Plex account token and placed ahead of
the XMLTV guide.

```yaml
spec:
  guideSources:
    plex:
      credentialsRef:
        name: plex-token
        key: token
      lineups:
        - <a Plex cloud lineup id>
      refresh: 24h
      rate: 2                   # requests per second, 1 to 10
```

`spec.plexGuide` goes further and puts the provider's channels on Plex's native guide: each
channel is paired with a station of one Plex lineup, and only paired channels reach Plex. Like
the lineup it starts as a dry run. With `plexGuide.enabled: false` the pairing is computed and
shown on each channel, and nothing changes until you set it `true`. A channel's
`epg.plex.station` overrides its pairing, and `epg.plex.off` keeps it off Plex.

## How a change reaches Plex

The executor serves each block's channel list and guide to Plex. When a block's guide changes,
cluster-plex has Plex reload that DVR's guide. Plex takes a lineup or guide change on its own
schedule, so a change can take up to half an hour to show in the Plex apps.
