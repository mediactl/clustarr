#!/usr/bin/env bash
#
# docs/book/check.sh -- the two things mdbook does not check for itself.
#
#   1. Every page under src/ is listed in src/SUMMARY.md. mdbook builds only
#      what the summary lists, so a page left out is silently not published.
#   2. Every relative link and image in the built site leads to a file of the
#      site, and a link's #fragment to a heading of that page. mdbook renders
#      a link to a page or heading that does not exist as written.
#
# The Makefile runs it after every build. It prints each finding and exits 1 if
# there is one.
set -euo pipefail

book=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
failed=0

# --- 1. Pages the summary does not list ---------------------------------------
while IFS= read -r page; do
  rel=${page#"${book}/src/"}
  if ! grep -qF "(${rel})" "${book}/src/SUMMARY.md"; then
    echo "check: src/${rel} is not listed in src/SUMMARY.md"
    failed=1
  fi
done < <(find "${book}/src" -name '*.md' ! -name SUMMARY.md | sort)

# --- 2. Links of the built site that lead nowhere -----------------------------
if [[ ! -d ${book}/book ]]; then
  echo "check: ${book}/book does not exist; run make build first"
  exit 1
fi

# print.html is every page on one, its links still relative to each page's own
# directory; 404.html is served from any path and links by the site's root.
pages=()
while IFS= read -r html; do
  pages+=("${html}")
done < <(find "${book}/book" -name '*.html' ! -name print.html ! -name 404.html | sort)

# Every id of every page, as "<page>#<id>": what a link's fragment must name.
declare -A anchors
for html in "${pages[@]}"; do
  while IFS= read -r id; do
    anchors["${html}#${id}"]=1
  done < <(grep -o -E ' id="[^"]*"' "${html}" | sed -E 's/^ id="//; s/"$//' || true)
done

for html in "${pages[@]}"; do
  dir=$(dirname "${html}")
  while IFS= read -r target; do
    fragment=
    [[ ${target} == *'#'* ]] && fragment=${target#*#}
    path=${target%%#*}
    path=${path%%\?*}
    if [[ -z ${path} ]]; then
      file=${html}
    else
      [[ ${path} == */ ]] && path="${path}index.html"
      if [[ ! -e ${dir}/${path} ]]; then
        echo "check: ${html#"${book}/book/"}: no such page or file: ${target}"
        failed=1
        continue
      fi
      file="$(cd "$(dirname "${dir}/${path}")" && pwd)/$(basename "${path}")"
    fi
    if [[ -n ${fragment} && ${file} == *.html && -z ${anchors["${file}#${fragment}"]:-} ]]; then
      echo "check: ${html#"${book}/book/"}: no such heading: ${target}"
      failed=1
    fi
  done < <(grep -o -E '(href|src)="[^"]*"' "${html}" |
    sed -E 's/^(href|src)="//; s/"$//' |
    grep -v -E '^([a-zA-Z][a-zA-Z0-9+.-]*:|/)' |
    sort -u)
done

exit "${failed}"
