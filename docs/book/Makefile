# The documentation book. `make book` and `make book-serve` at the repository
# root run `build` and `serve` here; .github/workflows/docs.yml runs `build`
# and publishes ./book to GitHub Pages.

GOBIN ?= $(shell go env GOPATH)/bin
# Where hack/book-tools.sh installs mdbook, mdbook-mermaid and crd-ref-docs, at
# the versions it pins. mdbook finds its preprocessor on PATH.
BOOK_TOOLS ?= $(GOBIN)/book-tools
export PATH := $(abspath $(BOOK_TOOLS)):$(PATH)

.PHONY: build
build: generate ## Build the book into ./book and check it.
	mdbook build
	./check.sh

.PHONY: serve
serve: generate ## Serve the book on http://localhost:3000 and rebuild it as its pages change.
	mdbook serve

.PHONY: generate
generate: tools ## Write the pages built from the rest of the tree (generate.sh).
	./generate.sh

.PHONY: check
check: ## Check the summary lists every page and the built site has no dead link (check.sh).
	./check.sh

.PHONY: tools
tools: ## Install the pinned tools into BOOK_TOOLS (hack/book-tools.sh).
	../../hack/book-tools.sh "$(BOOK_TOOLS)"

.PHONY: clean
clean: ## Remove the built site and everything generate wrote.
	rm -rf book mermaid.min.js mermaid-init.js theme/favicon.svg theme/favicon.png
	rm -f src/05_reference/01_api/*clustarr.io.md \
		src/03_topics/07_operations/04_autoscaling.md src/03_topics/07_operations/05_gpu-nodes.md \
		src/05_reference/03_observability.md src/05_reference/04_architecture-decisions.md

.PHONY: help
help: ## List the targets.
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*##/ {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)
