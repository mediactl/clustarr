# Package naming: nest, never concatenate

A package name is one short word. When a name would join two concepts
(`plexfilter`, `iptvchannel`, `artworksizes`), make the first the parent
directory and the second the child package instead: `plex/filter`,
`iptv/channel`, `artwork/sizes`.

- The import path carries the grouping; the package clause stays a single word (`package filter`).
- A parent directory may hold shared code of its own or be only a grouping directory.
- Applies to every new package and to any package you move or split. Do not rename existing concatenated packages as a drive-by; do it as its own change, and grep for every importer first.
- Existing packages that already follow this (`app/<svc>/agent`, `app/catalog/artwork/sizes`, `pkg/library/readwrite`) are the model.
- Never use `util`, `common`, `helpers` or `misc` as the child.
