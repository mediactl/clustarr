# Documentation

This book is an [mdBook](https://rust-lang.github.io/mdBook/) under `docs/book`, published to
GitHub Pages by the
[`docs` workflow](https://github.com/mediactl/clustarr/blob/main/.github/workflows/docs.yml) on
every push to `main` that touches it.

## Building it

```bash
make book           # build into docs/book/book and check it
make book-serve     # serve it at http://localhost:3000 and rebuild on change
```

The first run installs the pinned tools into `$(go env GOPATH)/bin/book-tools`: the `mdbook` and
`mdbook-mermaid` release binaries, verified by checksum, and `crd-ref-docs`, built with your Go.
Nothing needs a Rust toolchain. The versions and checksums are in
[`hack/book-tools.sh`](https://github.com/mediactl/clustarr/blob/main/hack/book-tools.sh).

## Layout

```text
docs/book/
  book.toml             mdBook's configuration
  Makefile              build, serve, generate, check, clean
  generate.sh           writes the generated pages
  check.sh              fails on an unlisted page or a dead link
  apiref/               crd-ref-docs configuration and templates
  theme/                the stylesheet
  src/
    SUMMARY.md          the table of contents
    00_introduction.md
    01_user/            concepts and the quick start
    02_installation/
    03_topics/          one directory per area
    04_developer/
    05_reference/
```

Sections and pages are numbered so that the directory reads in the book's order. `00.md` is a
section's own page.

## Adding a page

1. Write the file in the section it belongs to, with the next number.
2. Add it to `src/SUMMARY.md`. A page that is not listed fails the build, because mdBook would
   silently leave it out.
3. Run `make book`.

## Generated pages

Some pages are built from sources elsewhere in the repository, so that there is one copy to
keep right. They are written by `generate.sh` at build time and are not committed.

| Page | Built from |
| --- | --- |
| The [API reference](../05_reference/01_api/00.md), one page per group | The Go types under `api/`, by `crd-ref-docs` |
| [Autoscaling](../03_topics/07_operations/04_autoscaling.md) | `docs/autoscaling.md` |
| [GPU nodes](../03_topics/07_operations/05_gpu-nodes.md) | `docs/gpu-nodes.md` |
| [Observability](../05_reference/03_observability.md) | `docs/observability.md` |
| [Architecture decisions](../05_reference/04_architecture-decisions.md) | `docs/adr/README.md` |

Edit the source, not the page. Relative links in a copied record are rewritten to point at the
repository.

The [Helm values](../05_reference/02_helm-values.md) page includes `charts/clustarr/values.yaml`
itself, and several topic pages include a sample from `config/samples/` in the same way:

````markdown
```yaml
\{{#include ../../../../../config/samples/catalog_v1alpha1_overlayprofile.yaml}}
```
````

Prefer including a sample to pasting one: the samples are read by tests, and there is then one
copy to keep right.

## Writing

- Write for someone running Clustarr, not for someone who built it. Say what a setting does and
  when to change it.
- State a default only when you have read it from the CRD or the chart.
- Every YAML example should apply cleanly. Take field names from the API reference.
- Diagrams are [Mermaid](https://mermaid.js.org), in a fenced `mermaid` block.
- Call-outs use GitHub's syntax: `> [!NOTE]`, `> [!TIP]`, `> [!IMPORTANT]`, `> [!WARNING]`,
  `> [!CAUTION]`.
- A literal `<placeholder>` outside a code span is read as HTML. Put it in backticks.

## What the checks catch

`check.sh` runs after the build and fails on:

- a page under `src/` that `SUMMARY.md` does not list;
- a relative link or image in the built site that points at nothing.

mdBook itself does neither, which is why the script exists.
