# The Clustarr book

The documentation published at <https://mediactl.github.io/clustarr/>. It is an
[mdBook](https://rust-lang.github.io/mdBook/); the pages are the Markdown files under
[src/](src/), in the order [src/SUMMARY.md](src/SUMMARY.md) lists them.

## Preview it

From the repository root:

```sh
make book-serve     # http://localhost:3000, rebuilt as you save
make book           # build into docs/book/book and check pages and links
```

The first run installs the pinned tools into `$(go env GOPATH)/bin/book-tools`
([hack/book-tools.sh](../../hack/book-tools.sh)): the `mdbook` and `mdbook-mermaid` release
binaries, checked against their sha256, and `crd-ref-docs`, built with your Go. It needs Go,
`curl` and `tar`, and no Rust toolchain.

## What is here

| Path | What |
| --- | --- |
| `book.toml` | mdBook's configuration |
| `src/` | The pages. Sections and pages are numbered so the directory reads in the book's order; `00.md` is a section's own page |
| `generate.sh` | Writes the pages built from the rest of the tree: the API reference from `api/` (crd-ref-docs, with the templates under `apiref/`), and copies of `docs/autoscaling.md`, `docs/gpu-nodes.md`, `docs/observability.md` and `docs/adr/README.md` with their links pointed at the repository. None of them is committed |
| `check.sh` | Fails on a page `SUMMARY.md` does not list, and on a link in the built site that leads to no page or heading |
| `theme/custom.css` | The few styles the book adds |
| `Makefile` | `build`, `serve`, `generate`, `check`, `tools`, `clean` |

## Changing it

Add a page as a file in its section and a line in `src/SUMMARY.md`. Edit a generated page at its
source. The page [Documentation](src/04_developer/05_documentation.md) says the rest: how
samples and the chart's values are included, the call-out and diagram syntax, and what the checks
catch.

## Publishing

[.github/workflows/docs.yml](../../.github/workflows/docs.yml) builds the book on every pull
request that touches it or a source it is built from, and on a push to `main` deploys the result
to GitHub Pages. The repository's Pages source must be "GitHub Actions".
