#!/usr/bin/env bash
#
# docs/book/generate.sh -- writes the pages and assets of the book that are
# built from the rest of the tree, none of them committed (.gitignore lists
# each). The Makefile runs it before every build, with the book's tools on PATH.
#
#   src/05_reference/01_api/<group>.md   the API reference, one page per API
#                                        group, from the Go types under api/
#   the pages RECORDS names              documents that live elsewhere in the
#                                        repository, copied with their relative
#                                        links pointed at the repository
#   theme/favicon.*                      the web UI's icon
#   mermaid.min.js, mermaid-init.js      mdbook-mermaid's scripts
set -euo pipefail

book=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "${book}/../.." && pwd)
repo_url=${REPO_URL:-https://github.com/mediactl/clustarr}
branch=${REPO_BRANCH:-main}

# source (relative to the repository root) : page (relative to src/)
RECORDS=(
  "docs/autoscaling.md:03_topics/07_operations/04_autoscaling.md"
  "docs/gpu-nodes.md:03_topics/07_operations/05_gpu-nodes.md"
  "docs/observability.md:05_reference/03_observability.md"
  "docs/adr/README.md:05_reference/04_architecture-decisions.md"
)

# --- The API reference --------------------------------------------------------
api="${book}/src/05_reference/01_api"
rm -f "${api}"/*clustarr.io.md
(cd "${root}" && crd-ref-docs \
  --source-path=./api \
  --config="${book}/apiref/config.yaml" \
  --templates-dir="${book}/apiref/templates" \
  --renderer=markdown \
  --output-mode=group \
  --output-path="${api}" \
  --log-level=ERROR)

# A type of api/common belongs to no API group, so no page describes it and a
# link to it leads nowhere: such a link is left as the type's name.
for page in "${api}"/*clustarr.io.md; do
  awk '
    NR == FNR {
      if ($0 ~ /^#+ /) { id = tolower($0); sub(/^#+ +/, "", id); gsub(/[^a-z0-9_-]/, "", id); ids[id] = 1 }
      next
    }
    {
      out = ""; line = $0
      while (match(line, /\[[^]]*\]\(#[^)]*\)/)) {
        link = substr(line, RSTART, RLENGTH)
        text = link; sub(/^\[/, "", text); sub(/\]\(#[^)]*\)$/, "", text)
        id = link; sub(/^.*\(#/, "", id); sub(/\)$/, "", id)
        out = out substr(line, 1, RSTART - 1) ((id in ids) ? link : text)
        line = substr(line, RSTART + RLENGTH)
      }
      print out line
    }
  ' "${page}" "${page}" > "${page}.tmp"
  mv "${page}.tmp" "${page}"
done

# --- Records from elsewhere in the repository ---------------------------------
# A record's neighbours are not pages of the book, so each relative link becomes
# the file's address in the repository. A link with a scheme, an anchor of the
# page itself and a link with a title are left as written.
for record in "${RECORDS[@]}"; do
  source=${record%%:*}
  page="${book}/src/${record#*:}"
  base="${repo_url}/blob/${branch}/$(dirname "${source}")"
  mkdir -p "$(dirname "${page}")"
  {
    sed -E "s~\]\(([^)#:[:space:]]+)(#[^)[:space:]]*)?\)~](${base}/\1\2)~g" "${root}/${source}"
    # shellcheck disable=SC2016 # the backticks are Markdown
    printf '\n---\n\n*This page is built from [`%s`](%s/blob/%s/%s) in the repository; edit it there.*\n' \
      "${source}" "${repo_url}" "${branch}" "${source}"
  } > "${page}"
done

# --- Assets -------------------------------------------------------------------
mkdir -p "${book}/theme"
cp "${root}/ui/assets/images/icons/app-icon.svg" "${book}/theme/favicon.svg"
cp "${root}/ui/assets/images/icons/icon-192.png" "${book}/theme/favicon.png"
(cd "${book}" && mdbook-mermaid install . >/dev/null 2>&1)
