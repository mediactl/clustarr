#!/usr/bin/env bash
#
# hack/book-tools.sh <dir> -- installs the tools the documentation book
# (docs/book) is built with into <dir>, at the versions pinned here:
#
#   mdbook           the site generator, a release binary
#   mdbook-mermaid   its preprocessor for the ```mermaid diagrams, a release binary
#   crd-ref-docs     the API reference generator, built with the local Go
#
# A release binary is fetched from its project's GitHub release and checked
# against the sha256 below before it is unpacked; a platform with no pinned
# asset fails rather than fetch an unverified one (as `make css` does for
# Tailwind). crd-ref-docs reads api/ with go/packages, so it is built with the
# Go that compiles this module rather than downloaded: a release binary built
# with an older Go refuses a go.mod that names a newer one.
#
# <dir> holds a stamp of what was installed; a run that finds its own stamp
# does nothing, and a version bump here re-installs. docs/book/Makefile calls
# this before every build, and the docs workflow caches <dir> on this file's hash
# and the Go version.
set -euo pipefail

dir=${1:?usage: hack/book-tools.sh <dir>}

MDBOOK_VERSION=0.5.4
MDBOOK_MERMAID_VERSION=0.17.1
CRD_REF_DOCS_VERSION=v0.3.0

case "$(uname -s)_$(uname -m)" in
  Linux_x86_64)
    target=x86_64-unknown-linux-musl
    mdbook_sha256=5222beabd3e37dc5be0d18ff99b79058469354db5c220153a1b92db5ba12be89
    mermaid_sha256=42aca57eea8521971cc595fe4bb853c5b8b7d9f7138a2ec9f14a0a72c210922d
    ;;
  Linux_aarch64 | Linux_arm64)
    target=aarch64-unknown-linux-musl
    mdbook_sha256=753e5c5c363ee8a56972344dcf91466f005a51db84a7aeffe427ae3ef83d6d44
    mermaid_sha256=b1782ecaf775bfbe069dead6cdd8ac7cc739d5e62d138bd0e800efec6467cf3a
    ;;
  Darwin_x86_64)
    target=x86_64-apple-darwin
    mdbook_sha256=a47d7bf0d5d670cff9ee6cce95537cbeb62dc10704d9e7131ffbd13e2b59a5de
    mermaid_sha256=9b752cc4f26251eaa5d85564345a6f7c8447a922ba6acbfa6ee4f2a17a68ef7e
    ;;
  Darwin_arm64)
    target=aarch64-apple-darwin
    mdbook_sha256=03e8a6d8b13a2971e0b3280affd03b388373c1485e26f73407c3a76b0b1838df
    mermaid_sha256=5be76bfffefd36efe5abf876c52530ba03c16df5f44c94164cc9ca88d16df1e1
    ;;
  *)
    echo "book-tools: no pinned mdbook release for $(uname -s) $(uname -m); add one to hack/book-tools.sh" >&2
    exit 1
    ;;
esac

# The Go that built crd-ref-docs is part of the stamp: a newer Go in go.mod
# needs it built again.
stamp="mdbook-${MDBOOK_VERSION} mdbook-mermaid-${MDBOOK_MERMAID_VERSION} crd-ref-docs-${CRD_REF_DOCS_VERSION} $(go env GOVERSION) ${target}"
if [[ -f ${dir}/.stamp && $(<"${dir}/.stamp") == "${stamp}" ]]; then
  exit 0
fi

mkdir -p "${dir}"
rm -f "${dir}/.stamp"
tmp=$(mktemp -d)
trap 'rm -rf "${tmp}"' EXIT

sha256() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

# fetch <url> <sha256> <binary>: downloads the release archive, checks it and
# unpacks its one binary into <dir>.
fetch() {
  local url=$1 want=$2 binary=$3 got
  echo "book-tools: ${url}"
  curl -fsSL --retry 3 -o "${tmp}/${binary}.tar.gz" "${url}"
  got=$(sha256 "${tmp}/${binary}.tar.gz")
  if [[ ${got} != "${want}" ]]; then
    echo "book-tools: ${binary}: sha256 ${got}, want ${want}" >&2
    exit 1
  fi
  tar -xzf "${tmp}/${binary}.tar.gz" -C "${dir}" "${binary}"
  chmod +x "${dir}/${binary}"
}

fetch "https://github.com/rust-lang/mdBook/releases/download/v${MDBOOK_VERSION}/mdbook-v${MDBOOK_VERSION}-${target}.tar.gz" \
  "${mdbook_sha256}" mdbook
fetch "https://github.com/badboy/mdbook-mermaid/releases/download/v${MDBOOK_MERMAID_VERSION}/mdbook-mermaid-v${MDBOOK_MERMAID_VERSION}-${target}.tar.gz" \
  "${mermaid_sha256}" mdbook-mermaid

echo "book-tools: go install github.com/elastic/crd-ref-docs@${CRD_REF_DOCS_VERSION}"
GOBIN=$(cd "${dir}" && pwd) GOFLAGS='' go install "github.com/elastic/crd-ref-docs@${CRD_REF_DOCS_VERSION}"

echo "${stamp}" > "${dir}/.stamp"
