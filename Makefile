# Clustarr build tooling. Targets follow kubebuilder conventions.

GOBIN ?= $(shell go env GOPATH)/bin
CONTROLLER_GEN ?= $(GOBIN)/controller-gen
SETUP_ENVTEST ?= $(GOBIN)/setup-envtest
KUSTOMIZE ?= $(GOBIN)/kustomize
GOLANGCI_LINT ?= $(GOBIN)/golangci-lint-v2
ENVTEST_K8S_VERSION ?= 1.37.0
# PG_ASSETS is a cache directory embedded-postgres downloads its Postgres
# binaries into (spec §A.2), the way SETUP_ENVTEST populates
# KUBEBUILDER_ASSETS. `make pg-assets` populates it once; `test` and
# test-race export it as CLUSTARR_PG_ASSETS so pkg/relindex's
# TestPostgresStoreContract runs instead of skipping.
PG_ASSETS ?= $(GOBIN)/pg-assets
# NATIVE_ASSETS holds what the native tests load and compare against
# (hack/native-assets.sh, spec §10.1.6): FFmpeg 9's libraries and libffshim,
# ONNX Runtime, libpar2shim, and the test-only par2 CLI (no ffmpeg or
# ffprobe program: tests make their media on ffgo). ffgo finds libavutil, libavcodec and libavformat only through
# LD_LIBRARY_PATH and fixed system directories, at package init, so the
# variable must be in the test process's environment from the start;
# FFGO_SHIM_DIR locates only the shim. CLUSTARR_REQUIRE_TOOLS=1 turns a
# missing tool (FFmpeg, the shims, ONNX Runtime, helm, kustomize,
# KUBEBUILDER_ASSETS) into a failure instead of a skip (OD44).
NATIVE_ASSETS ?= $(GOBIN)/native-assets
NATIVE_ENV = LD_LIBRARY_PATH="$(NATIVE_ASSETS)/lib" \
	CLUSTARR_NATIVE_ASSETS="$(NATIVE_ASSETS)" \
	FFGO_SHIM_DIR="$(NATIVE_ASSETS)/lib" \
	ORT_LIB_PATH="$(NATIVE_ASSETS)/lib/libonnxruntime.so" \
	PAR2GO_LIB="$(NATIVE_ASSETS)/lib/libpar2shim.so" \
	PAR2GO_REQUIRE=1 \
	PATH="$(NATIVE_ASSETS)/bin:$$PATH" \
	CLUSTARR_REQUIRE_TOOLS=1 \
	CLUSTARR_FFGO_REQUIRE=1

IMG ?= ghcr.io/mediactl/clustarr:dev
NATIVE_IMG ?= ghcr.io/mediactl/clustarr/native:dev
NATIVE_DEBUG_IMG ?= ghcr.io/mediactl/clustarr/native-debug:dev
# The model image (images/Dockerfile.model, ADR-0036): the engine of a
# Model's pod. MODEL_TARGET is which of its two builds MODEL_IMG is: the
# default, model-cpu, is llama.cpp's CPU build, 73 MB, what the kind rig
# loads; model is the released image, which on amd64 carries llama.cpp's
# CUDA build and the CUDA runtime, 2 GB.
MODEL_IMG ?= ghcr.io/mediactl/clustarr/model:dev
MODEL_TARGET ?= model-cpu
IMAGE_VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
FIXTURES_IMG ?= ghcr.io/mediactl/clustarr/e2e-fixtures:dev
# The ffgo fork (github.com/mediactl/ffgo, a go.mod replace of the upstream
# module path at a published v0.0.0-clustarr.N tag since 2026-10-27) and
# par2go are published modules: `go mod download` fetches both, in the
# images too, and no build context names a working tree. PAR2GO_VERSION is
# go.mod's version of par2go, which native-assets and the native image's
# par2 stage download the release asset of (upgrade guide U1).
PAR2GO_VERSION := $(shell go list -m -f '{{.Version}}' github.com/mediactl/par2go 2>/dev/null)

API_PATHS := ./api/...
CRD_DIR := config/crd/bases
# The library kinds (ADR-0024), by the file controller-gen names their CRD.
# `make manifests` moves each out of CRD_DIR into LIBRARY_SCHEMA_DIR, so none
# reaches kustomize, the chart or envtest as a CRD. A kind joins this list in
# the wave that moves it.
LIBRARY_SCHEMA_DIR := pkg/library/schemas
LIBRARY_RESOURCES := catalog.clustarr.io_albums catalog.clustarr.io_audiobooks catalog.clustarr.io_books \
	catalog.clustarr.io_episodes catalog.clustarr.io_issues catalog.clustarr.io_mediafiles \
	catalog.clustarr.io_movies catalog.clustarr.io_series catalog.clustarr.io_artists \
	catalog.clustarr.io_authors catalog.clustarr.io_comics

# The RBAC ClusterRoles `make manifests` generates, one per identity that runs
# under its own ServiceAccount (spec 2026-10-06 §4.6, §10.2.4): the manager,
# each agent domain's Deployment, and grab-engine, the identity of the engine
# pods the manager's DownloadClient controller renders. ui's role is
# hand-written (config/rbac/ui_role.yaml); markers and the transcode pool and
# graft Jobs run with no ServiceAccount token and hold no role.
#
# Each role is generated from exactly the packages in RBAC_PATHS_<role>,
# written to config/rbac/<role>_role.yaml (hyphens as underscores) as
# ClusterRole clustarr-<role>-role. The paths are explicit: a glob such as
# ./app/catalog/... cannot separate the manager's controllers from the
# agents' workers, and a role holds only what its process runs. The manager
# role alone grants writes: no package an agent links carries a write marker
# (ADR-0019, A7.2), so every agent role and the engine role hold get, list
# and watch only, secrets get only. Each RBAC_PATHS_* stays on one line: the
# guards read this file line by line.
#
# test/guards reads RBAC_ROLES and RBAC_PATHS_* from here rather than
# restating them: TestEveryPackageWithRBACMarkersIsInARole fails when a
# package with markers is in no role, TestEachRoleCoversTheMarkedPackagesItsHomeLinks
# when a role's paths and what its process links disagree,
# TestConfigRBACHoldsOnlyKnownRoleFiles when config/rbac keeps a retired role,
# TestNoAgentRoleGrantsAWriteVerb when an agent role grants a write, and
# TestChartRBACMatchesTheGeneratedRoles holds the chart's copies to these
# files byte for byte.
RBAC_ROLES := manager agent-catalog agent-events agent-metadata agent-import agent-index agent-caption agent-trailers grab-engine
RBAC_PATHS_manager := ./app/catalog/controller/... ./app/catalog/history/replay ./app/catalog/worker/history ./app/catalog/segmentplan ./app/catalog/artwork ./app/remediation/... ./app/intake/... ./app/dispatch/... ./app/import/controller/... ./app/import/manager/... ./app/indexer/controller/... ./app/indexer/manager ./app/indexer/bundle/... ./app/indexer/clients ./app/indexer/proxy ./app/indexer/status/... ./app/grab/controller/... ./app/transcode/controller/... ./app/transcode/status ./app/transcode/admission ./app/caption/controller/... ./app/caption/providerset ./app/autoscale/... ./app/livetv/... ./app/dataservice ./app/recommend/controller/... ./app/inference/...
RBAC_PATHS_agent-catalog := ./app/catalog/worker/search ./app/catalog/worker/artwork
RBAC_PATHS_agent-events := ./app/catalog/worker/rssmatcher
RBAC_PATHS_agent-metadata := ./app/catalog/metadata/... ./app/catalog/worker/markers
RBAC_PATHS_agent-import := ./app/import/worker/...
RBAC_PATHS_agent-index := ./app/indexer/agent ./app/indexer/clients ./app/indexer/clientcache ./app/indexer/proxy ./app/indexer/search ./app/indexer/query ./app/indexer/download ./app/indexer/facade ./app/indexer/worker/...
RBAC_PATHS_agent-caption := ./app/caption/worker/... ./app/caption/providerset/...
RBAC_PATHS_agent-trailers := ./app/trailers/...
RBAC_PATHS_grab-engine := ./app/grab/engine/... ./app/grab/agent/...

.PHONY: all
all: generate manifests build

##@ Development

# controller-gen v0.22.0's applyconfiguration generator ignores output rules: it
# writes straight to disk at <pkg dir>/<kubebuilder:ac:output:package>, so no
# output:applyconfiguration:dir flag is passed below (it is silently discarded).
# Generation is opt-in per package via +kubebuilder:ac:generate=true and the
# destination is set per group by +kubebuilder:ac:output:package, both in each
# groupversion_info.go. The generator nests each group under its own name
# (api/applyconfiguration/<group>/<group>/<version>); hack/flatten-applyconfiguration.sh
# moves every version up to api/applyconfiguration/<group>/<version> and rewrites
# the imports. A shared output root is no fix: the groups would share one
# internal/internal.go and the last group's schema would overwrite the rest.
.PHONY: generate
generate: ## Generate DeepCopy and apply-configuration code.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="$(API_PATHS)"
	$(CONTROLLER_GEN) applyconfiguration:headerFile="hack/boilerplate.go.txt" paths="$(API_PATHS)"
	hack/flatten-applyconfiguration.sh

# No templ binary is installed; `go run` against the version go.mod already
# pins (v0.3.1118) generates the same *_templ.go it would, without adding a
# tool dependency. The generated files are committed, so a generator change
# can never break a build unattended -- this target is for regenerating them
# after editing a .templ file, not a build-time step.
.PHONY: brand-gate
brand-gate: ## Fail if a retired *arr brand name appears outside the records.
	hack/brand-gate.sh

.PHONY: templ
templ: ## Regenerate ui/views/*_templ.go and ui/components/*/*_templ.go from their .templ sources.
	go run github.com/a-h/templ/cmd/templ@v0.3.1118 generate

# The data service's API (ADR-0028): proto/clustarr/v1/*.proto (package
# clustarr.v1) into pkg/data/pb. The generated files are committed, as templ's are. protoc
# is the system's (libprotoc 36.1 made the committed files); its two Go
# plugins are installed here at pinned versions -- protoc-gen-go at the
# version go.mod holds google.golang.org/protobuf at, so the generated code
# and its runtime agree.
PROTOC_GEN_GO_VERSION ?= v1.36.12
PROTOC_GEN_GO_GRPC_VERSION ?= v1.6.2
PROTO_MODULE := github.com/mediactl/clustarr

.PHONY: proto
proto: ## Regenerate pkg/data/pb from proto/ (needs protoc on PATH).
	GOBIN=$(GOBIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN=$(GOBIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)
	PATH="$(GOBIN):$$PATH" protoc -I proto \
		--go_out=. --go_opt=module=$(PROTO_MODULE) \
		--go-grpc_out=. --go-grpc_opt=module=$(PROTO_MODULE) \
		proto/clustarr/v1/*.proto

# Tailwind's standalone CLI is a platform binary, not a Go module -- Phase G
# ruling R4 (docs/superpowers/plans/2026-09-23-phase-g-parity.md) is no Node
# and no new Go dependency for a CSS build step. Pinned to v4.3.3 (the
# standalone CLI's latest release as of 2026-09-23; there is no older LTS
# line to track) with a sha256 recorded per asset below, verified against
# that release's sha256sums.txt, so a corrupted or substituted download
# fails loudly instead of silently changing the CSS that ui/static.go later
# embeds. Like `templ`, this is a standalone target: `make build` never
# invokes it, and the output (ui/static/app.css) is committed so a build
# never needs the tailwindcss binary at all.
TAILWINDCSS_VERSION ?= 4.3.3
TAILWINDCSS ?= $(GOBIN)/tailwindcss-$(TAILWINDCSS_VERSION)
TAILWINDCSS_OS := $(shell go env GOOS)
TAILWINDCSS_ARCH := $(shell go env GOARCH)

# Maps GOOS/GOARCH to the asset name tailwindlabs/tailwindcss publishes at
# https://github.com/tailwindlabs/tailwindcss/releases/download/v$(TAILWINDCSS_VERSION)/<asset>
# and to that asset's sha256. Only the platforms this project is built and
# developed on are listed; an unlisted GOOS/GOARCH fails the target rather
# than fetching an unverified binary.
ifeq ($(TAILWINDCSS_OS)_$(TAILWINDCSS_ARCH),linux_amd64)
TAILWINDCSS_ASSET := tailwindcss-linux-x64
TAILWINDCSS_SHA256 := dc61b3ac6b8c9ca874c0cc4c57b2409791a64c5540404ca5f5367360babc313a
else ifeq ($(TAILWINDCSS_OS)_$(TAILWINDCSS_ARCH),linux_arm64)
TAILWINDCSS_ASSET := tailwindcss-linux-arm64
TAILWINDCSS_SHA256 := 55fd0b241214eff3de1e8ee4f22796662f2d2e7a49bcfca7477cfd0bac398195
else ifeq ($(TAILWINDCSS_OS)_$(TAILWINDCSS_ARCH),darwin_amd64)
TAILWINDCSS_ASSET := tailwindcss-macos-x64
TAILWINDCSS_SHA256 := 7922e0953f2110c05976e3bf58f14e643d90427575e766b7d433f5f80cbee7e1
else ifeq ($(TAILWINDCSS_OS)_$(TAILWINDCSS_ARCH),darwin_arm64)
TAILWINDCSS_ASSET := tailwindcss-macos-arm64
TAILWINDCSS_SHA256 := cdf646702987a743464dff4d9c60fd4480d1c1e73dd819a9a67f1078815dce9d
endif

.PHONY: css
css: ## Build ui/static/app.css with the standalone Tailwind CLI (downloads it into GOBIN if absent).
	@if [ -z "$(TAILWINDCSS_ASSET)" ]; then \
		echo "no pinned tailwindcss release asset for GOOS=$(TAILWINDCSS_OS) GOARCH=$(TAILWINDCSS_ARCH); add one to the Makefile"; \
		exit 1; \
	fi
	@if [ ! -x "$(TAILWINDCSS)" ]; then \
		echo "downloading tailwindcss v$(TAILWINDCSS_VERSION) ($(TAILWINDCSS_ASSET)) into $(TAILWINDCSS)"; \
		curl -fsSL -o "$(TAILWINDCSS).tmp" "https://github.com/tailwindlabs/tailwindcss/releases/download/v$(TAILWINDCSS_VERSION)/$(TAILWINDCSS_ASSET)"; \
		echo "$(TAILWINDCSS_SHA256)  $(TAILWINDCSS).tmp" | sha256sum -c -; \
		chmod +x "$(TAILWINDCSS).tmp"; \
		mv "$(TAILWINDCSS).tmp" "$(TAILWINDCSS)"; \
	fi
	$(TAILWINDCSS) -i ui/static/input.css -o ui/static/app.css -m

.PHONY: icons
icons: ## Render the installed app's icons (ui/static/icons/*.png, the apple-touch-icon) from their SVGs with rsvg-convert.
	@command -v rsvg-convert >/dev/null || { echo "rsvg-convert (librsvg) is required"; exit 1; }
	rsvg-convert -w 192 -h 192 ui/static/icons/app-icon.svg -o ui/static/icons/icon-192.png
	rsvg-convert -w 512 -h 512 ui/static/icons/app-icon.svg -o ui/static/icons/icon-512.png
	rsvg-convert -w 512 -h 512 ui/static/icons/app-icon-maskable.svg -o ui/static/icons/icon-maskable-512.png
	rsvg-convert -w 180 -h 180 ui/static/icons/app-icon.svg -o ui/static/apple-touch-icon.png

.PHONY: manifests
manifests: ## Generate CRDs and one RBAC ClusterRole per identity (RBAC_ROLES).
	$(CONTROLLER_GEN) crd paths="$(API_PATHS)" output:crd:artifacts:config=$(CRD_DIR)
	@# A library kind (ADR-0024) is a row in Postgres, not a custom resource:
	@# its CRD is its schema, embedded by pkg/library and installed nowhere.
	$(foreach r,$(LIBRARY_RESOURCES),mv $(CRD_DIR)/$(r).yaml $(LIBRARY_SCHEMA_DIR)/$(r).yaml;)
	@mkdir -p config/rbac
	$(foreach role,$(RBAC_ROLES),$(CONTROLLER_GEN) rbac:roleName=clustarr-$(role)-role $(foreach p,$(RBAC_PATHS_$(role)),paths=$(p)) output:rbac:stdout > config/rbac/$(subst -,_,$(role))_role.yaml.tmp && mv config/rbac/$(subst -,_,$(role))_role.yaml.tmp config/rbac/$(subst -,_,$(role))_role.yaml &&) true

.PHONY: fmt
fmt: ## Run gofmt.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet.
	go vet ./...

.PHONY: lint
lint: ## Run golangci-lint.
	$(GOLANGCI_LINT) run ./...

.PHONY: tidy
tidy: ## Tidy go.mod.
	go mod tidy

# The documentation book (docs/book, an mdBook published to GitHub Pages by
# .github/workflows/docs.yml). Its tools are pinned in hack/book-tools.sh and
# installed into GOBIN/book-tools on first use; docs/book/Makefile has the
# rest of its targets.
.PHONY: book
book: ## Build the documentation book into docs/book/book and check its pages and links.
	$(MAKE) -C docs/book build

.PHONY: book-serve
book-serve: ## Serve the documentation book on http://localhost:3000, rebuilding as pages change.
	$(MAKE) -C docs/book serve

##@ Build

.PHONY: cardigann-bundle
cardigann-bundle: ## Re-pack .data/Definitions into the embedded Cardigann corpus (app/indexer/bundle/embedded).
	go run ./hack/pack-cardigann -src .data/Definitions -out app/indexer/bundle/embedded/definitions.zip

LDFLAGS := -s -w -X github.com/mediactl/clustarr/pkg/version.Version=$(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# grpcnotrace drops gRPC's golang.org/x/net/trace, which every binary links
# through OpenTelemetry's OTLP exporters (the HTTP one too): its init keeps
# html/template reachable, and a reachable text/template turns off the
# linker's method dead-code elimination for the whole binary (2026-10-07:
# markers 26.6 -> 21.6 MB, transcode 27.0 -> 20.7 MB). The images build with
# the same tag, and test/deadcode holds all three places to it.
GOTAGS ?= grpcnotrace

.PHONY: build
build: ## Build bin/manager, bin/ui, bin/livetv, bin/agent, bin/markers, bin/transcode and bin/model, each as its image does (spec §3.9).
	CGO_ENABLED=0 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/manager ./cmd/manager
	CGO_ENABLED=0 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/ui ./cmd/ui
	CGO_ENABLED=0 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/livetv ./cmd/livetv
	CGO_ENABLED=1 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/agent ./cmd/agent
	CGO_ENABLED=0 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/markers ./cmd/markers
	CGO_ENABLED=0 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/transcode ./cmd/transcode
	CGO_ENABLED=0 go build -trimpath -tags "$(GOTAGS)" -ldflags "$(LDFLAGS)" -o bin/model ./cmd/model

.PHONY: docker-build
docker-build: ## Build the clustarr (manager, ui), native (agent, markers, transcode) and model images.
	docker build --build-arg VERSION=$(IMAGE_VERSION) -f images/Dockerfile.clustarr --target clustarr -t $(IMG) .
	docker build --build-arg VERSION=$(IMAGE_VERSION) --build-arg PAR2GO_VERSION=$(PAR2GO_VERSION) -f images/Dockerfile.native --target native -t $(NATIVE_IMG) .
	docker build --build-arg VERSION=$(IMAGE_VERSION) -f images/Dockerfile.model --target $(MODEL_TARGET) -t $(MODEL_IMG) .

# The clustarr image (manager, ui) for amd64 and arm64: the control-plane
# placement design (2026-10-21, §6) runs both on the arm64 control-plane nodes.
# A two-platform push needs a docker-container buildx builder; for a local
# check, BUILDX_PLATFORMS=linux/arm64 BUILDX_OUTPUT=--load.
BUILDX_PLATFORMS ?= linux/amd64,linux/arm64
BUILDX_OUTPUT ?= --push

.PHONY: docker-buildx-clustarr
docker-buildx-clustarr: ## Build (and push) the clustarr image for amd64 and arm64.
	docker buildx build --platform $(BUILDX_PLATFORMS) --build-arg VERSION=$(IMAGE_VERSION) -f images/Dockerfile.clustarr --target clustarr -t $(IMG) $(BUILDX_OUTPUT) .

# The model image alone (ADR-0036); MODEL_TARGET=model for the released
# build with the CUDA runtime.
.PHONY: docker-build-model
docker-build-model: ## Build the model image (MODEL_TARGET: model-cpu or model).
	docker build --build-arg VERSION=$(IMAGE_VERSION) -f images/Dockerfile.model --target $(MODEL_TARGET) -t $(MODEL_IMG) .

# There is no CUDA image of FFmpeg (docs/adr/0015-no-cuda-image.md): nvidia
# pools run the native image, the NVIDIA container runtime injecting the
# driver. The model image is the exception ADR-0036 records.
.PHONY: docker-build-native
docker-build-native: ## Build the native image and its -debug twin.
	docker build --build-arg VERSION=$(IMAGE_VERSION) --build-arg PAR2GO_VERSION=$(PAR2GO_VERSION) -f images/Dockerfile.native --target native -t $(NATIVE_IMG) .
	docker build --build-arg VERSION=$(IMAGE_VERSION) --build-arg PAR2GO_VERSION=$(PAR2GO_VERSION) -f images/Dockerfile.native --target native-debug -t $(NATIVE_DEBUG_IMG) .

# The classes the native image is self-checked for: it serves every pool,
# cpu, nvidia and intel (ADR 0015). NATIVE_CHECKS is the native image's list
# for hack/image-checks.sh, self-check:par2-child included (the usenet
# engine's repair child, spec §8.7). The debug image's list adds
# ffmpeg-libraries (upgrade guide U3).
NATIVE_CLASSES ?= cpu cuda intel
NATIVE_CHECKS ?= $(foreach c,$(NATIVE_CLASSES),self-check:transcode:$(c)) self-check:agent self-check:markers self-check:par2-child version:agent version:markers version:transcode no-shell

.PHONY: docker-build-fixtures
docker-build-fixtures: ## Build the e2e fixture image.
	docker build -f images/Dockerfile.e2e-fixtures -t $(FIXTURES_IMG) .

.PHONY: docker-selfcheck
docker-selfcheck: ## Check the built images as CI and the release do (hack/image-checks.sh).
	hack/image-checks.sh $(IMG) version:manager version:ui no-shell
	hack/image-checks.sh $(NATIVE_IMG) $(NATIVE_CHECKS)
	hack/image-checks.sh $(NATIVE_DEBUG_IMG) notices no-media-executables ffmpeg-libraries
	hack/image-checks.sh $(MODEL_IMG) version:model no-shell

##@ Test

.PHONY: test
# TEST_PARALLEL caps how many packages run at once. Around fifteen packages
# each stand up their own envtest control plane, and running them all together
# starves the apiservers: suites fail in a DIFFERENT package on each run, pass
# 3/3 in isolation, and read as a mystery flake rather than as contention.
# Raise it on a bigger machine; lower it if the flake reappears.
# Lower this if envtest suites start failing with "timeout waiting for process
# kube-apiserver to start". Each suite runs its own control plane, so the limit
# is the machine's, not the code's -- and the failure lands in a DIFFERENT
# package on each run, which reads as a mystery flake rather than as contention.
# 4 is comfortable on an idle machine; a box already running other clusters
# wants 2.
TEST_PARALLEL ?= 4

.PHONY: test-race
# -timeout 60m: the transcode envtests took some 460 s without the race
# detector, which multiplies that several times; go's 10m default panics.
test-race: envtest pg-assets native-assets chart-deps ## Run the suites under the race detector.
	@mkdir -p "$${CLUSTARR_TEST_MEDIA_ROOT:-/data/media}" 2>/dev/null || true
	KUBEBUILDER_ASSETS="$(shell $(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) -p path)" \
	CLUSTARR_PG_ASSETS="$(PG_ASSETS)" \
	$(NATIVE_ENV) \
	go test ./... -race -p $(TEST_PARALLEL) -timeout 60m

# The strict ownership observer's findings: the run fails on any
# (hack/ownership-gate.sh; the ADR-0025 batch, before phase D).
OWNERSHIP_FINDINGS ?= $(CURDIR)/bin/ownership-findings.jsonl

# -timeout 20m: the transcode envtests took some 460 s alone and passed
# go's 10m default under the whole suite's load (2026-10-06).
test: envtest pg-assets native-assets chart-deps ## Run unit and envtest suites; a missing tool or an ownership finding fails.
	@mkdir -p "$${CLUSTARR_TEST_MEDIA_ROOT:-/data/media}" 2>/dev/null || echo "warning: could not create $${CLUSTARR_TEST_MEDIA_ROOT:-/data/media}; the import scan suites will skip"
	@mkdir -p "$(dir $(OWNERSHIP_FINDINGS))" && : > "$(OWNERSHIP_FINDINGS)"
	KUBEBUILDER_ASSETS="$(shell $(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) -p path)" \
	CLUSTARR_PG_ASSETS="$(PG_ASSETS)" \
	CLUSTARR_OWNERSHIP_FINDINGS="$(OWNERSHIP_FINDINGS)" \
	$(NATIVE_ENV) \
	go test ./... -p $(TEST_PARALLEL) -timeout 20m -coverprofile cover.out; \
	status=$$?; hack/ownership-gate.sh "$(OWNERSHIP_FINDINGS)" || status=1; exit $$status

# test-pkgs runs the named packages' unit and Postgres suites through the
# ownership gate, as the per-commit rule does (the ADR-0025 batch: the
# architect, C5): make test-pkgs PKGS="./app/remediation/... ./test/guards/".
# The envtest suites skip (no KUBEBUILDER_ASSETS; the batch runs them once,
# at its end, under make test): CLUSTARR_REQUIRE_TOOLS=0 after NATIVE_ENV,
# whose =1 would fail them instead (make test keeps it). Each package's line
# says how many tests ran and how many skipped (hack/gotest-summary.py), so
# "ok" over a package of envtests alone reads "0 run" and is marked. Its findings go to a file of their own, so a
# full run's are never overwritten.
PKGS ?= ./...
OWNERSHIP_FINDINGS_PKGS ?= $(CURDIR)/bin/ownership-findings-pkgs.jsonl
.PHONY: test-pkgs
test-pkgs: pg-assets ## Run PKGS' unit and Postgres suites (no envtest) through the ownership gate.
	@mkdir -p "$(dir $(OWNERSHIP_FINDINGS_PKGS))" && : > "$(OWNERSHIP_FINDINGS_PKGS)"
	env -u KUBEBUILDER_ASSETS \
	CLUSTARR_PG_ASSETS="$(PG_ASSETS)" \
	CLUSTARR_OWNERSHIP_FINDINGS="$(OWNERSHIP_FINDINGS_PKGS)" \
	$(NATIVE_ENV) \
	CLUSTARR_REQUIRE_TOOLS=0 \
	go test $(PKGS) -json -p $(TEST_PARALLEL) -count=1 -timeout 20m | hack/gotest-summary.py; \
	status=$$?; hack/ownership-gate.sh "$(OWNERSHIP_FINDINGS_PKGS)" || status=1; exit $$status

.PHONY: test-unit
test-unit: ## Run unit tests only (no envtest, no pg-assets).
	go test -short ./...

.PHONY: envtest
envtest: ## Download envtest binaries.
	$(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) -p path >/dev/null

.PHONY: pg-assets
pg-assets: ## Download the embedded Postgres binary for pkg/relindex's Postgres tests.
	go run ./hack/pgassets $(PG_ASSETS)

.PHONY: native-assets
native-assets: ## FFmpeg 9 shared libs + libffshim, ONNX Runtime, libpar2shim and the test-only CLIs (hack/native-assets.sh).
	hack/native-assets.sh $(NATIVE_ASSETS)

# A fresh clone or worktree has no charts/clustarr/charts (gitignored), and
# helm template refuses a chart whose dependencies are missing, which reads
# as a chart/kustomize disagreement rather than a missing artifact.
.PHONY: chart-deps
chart-deps: ## Vendor the chart's nats, cloudnative-pg, external-secrets and seaweedfs archives when charts/clustarr/charts lacks them.
	@ls charts/clustarr/charts/nats-*.tgz charts/clustarr/charts/cloudnative-pg-*.tgz charts/clustarr/charts/external-secrets-*.tgz charts/clustarr/charts/seaweedfs-*.tgz >/dev/null 2>&1 || { \
	  helm repo add nats https://nats-io.github.io/k8s/helm/charts/ --force-update && \
	  helm repo add cloudnative-pg https://cloudnative-pg.github.io/charts --force-update && \
	  helm repo add external-secrets https://charts.external-secrets.io --force-update && \
	  helm repo add seaweedfs https://seaweedfs.github.io/seaweedfs/helm --force-update && \
	  helm dependency build charts/clustarr; }

# Extra arguments appended to the e2e `go test` invocation, e.g.
#   make e2e E2E_ARGS="-run TestLibraryRescan -v"
# hack/e2e.sh forwards its own E2E_ARGS through here rather than restating the
# go test line, so the script and this target cannot drift apart.
E2E_ARGS ?=

.PHONY: e2e
e2e: ## Run kind-based end-to-end tests. E2E_ARGS="-run ..." appends go test flags.
	go test ./test/e2e/... -tags e2e -timeout 60m $(E2E_ARGS)

##@ Deploy

.PHONY: install
install: manifests ## Install CRDs into the current cluster.
	$(KUSTOMIZE) build config/crd | kubectl apply --server-side -f -

.PHONY: uninstall
uninstall: manifests ## Remove CRDs from the current cluster.
	$(KUSTOMIZE) build config/crd | kubectl delete --ignore-not-found -f -

.PHONY: deploy
deploy: manifests ## Deploy controllers into the current cluster.
	$(KUSTOMIZE) build config/default | kubectl apply --server-side -f -

.PHONY: kind-up
kind-up: ## Create a local kind cluster with NATS.
	hack/kind.sh up

.PHONY: kind-load
kind-load: ## Load the clustarr, native and model images into kind, skipping any the node already holds.
	IMG=$(IMG) NATIVE_IMG=$(NATIVE_IMG) MODEL_IMG=$(MODEL_IMG) hack/kind.sh load

.PHONY: run-dev
run-dev: build native-assets ## Run the manager, six agents and the ui locally against the current kube context (hack/dev-run.sh, spec §3.10).
	NATIVE_ASSETS=$(NATIVE_ASSETS) NATIVE_IMG=$(NATIVE_IMG) hack/dev-run.sh

.PHONY: kind-down
kind-down:
	hack/kind.sh down

.PHONY: help
help:
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)
