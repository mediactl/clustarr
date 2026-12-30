# Object storage

Some of what Clustarr keeps is neither media nor a row: artwork in every size, the audio
fingerprints marker detection compares, Live TV's playlists and guides, and the `.nzb` files it
has fetched. These are objects in S3 buckets, one bucket per store, with an index of each
bucket's objects kept in NATS.

All of it can be fetched or computed again, so losing it costs time, not data.

## The bundled SeaweedFS

By default the chart installs SeaweedFS and uses only its S3 API. It is sized for three
control-plane nodes: three masters, three volume servers and three filers, one of each per node,
with every object on two volume servers.

A smaller cluster sets the counts to what it has:

```yaml
seaweedfs:
  master:
    replicas: 1
  volume:
    replicas: 1
  filer:
    replicas: 1
  global:
    seaweedfs:
      replicationPlacement: "000"   # one copy
```

The access keys are generated into the Secret `<release>-seaweedfs-s3-secret` and kept across
upgrades.

## An S3 of your own

```yaml
seaweedfs:
  enabled: false
objectStorage:
  endpoint: https://s3.example.internal   # path-style
  existingSecret: my-s3-keys
  accessKeyIDKey: access-key-id
  secretAccessKeyKey: secret-access-key
  readOnly:                               # the web UI's keys; it only reads
    accessKeyIDKey: access-key-id
    secretAccessKeyKey: secret-access-key
```

The manager creates the buckets it needs, so its key must be allowed to.

## Serving artwork from the bucket

The web UI serves artwork under `/art` by default. To let browsers and Plex load images
straight from the bucket, give it a public host; see
[Where it is kept](../03_processing/04_artwork-and-overlays.md#where-it-is-kept). Only the
artwork bucket reads anonymously, and only for `GET` and `HEAD`.
