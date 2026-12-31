# ADR-0036: A model's engine is clustarr's own Go server, calling llama.cpp through yzma

**Status:** Accepted, 2026-12-31, on the owner's direction ("For the llama-cpp calling
conventions and usage, we should at least borrow from github.com/hybridgroup/yzma or
reference it as a dep"; "we build the server with go which will make it much more
flexible for our k8s project"; "Begin Phase 1 - then implement the go based llama-cpp
server as specified") and, for the embeddings route and this record, "Do both". Built
and proven on kind; not serving on talos. Design and the as-built records:
`docs/superpowers/specs/2026-12-30-model-host-design.md`, sections 13 to 15.

## Context

ADR-0035 made a served model a `Model` the manager runs as one pod or none. Its phase 1
ran upstream `llama-server` in that pod and carried the server's command line in
`spec.args`. That left three things outside clustarr:

- The kind was a pass-through for another program's flags. The form could not name a
  setting, validate one or explain one, and a flag llama.cpp renamed would break a
  Model at its next start.
- What the pod does between requests was llama.cpp's server's to decide: how requests
  share a context, what a slot keeps, what a tool call looks like to the caller, what a
  probe is told while weights load, what it logs and counts.
- The recommender needs two things of a model on talos: a conversation with tool calls
  (Qwen4-35B-A3B today) and, for libraries with no ratings dataset, vectors of text
  cards (ADR-0034's `cards` encoder, nomic-embed-text). Two servers' worth of flags.

llama.cpp's C API (`llama.h`) exposes what its own server is built on: batches,
sequences, the attention cache's operations, samplers and grammars, pooled embeddings.
yzma binds that API from Go over `purego` and `libffi`, with no cgo, which is how this
tree already reaches FFmpeg (ffgo) and ONNX Runtime. It is a library: no listener, no
OpenAI API, no chat template with tools, no tool-call parser.

## Decisions

1. **The engine is `cmd/model`, a Go server of clustarr's own**, the seventh binary. No
   `llama-server` process runs. It makes the weights present (an `hf://` source
   downloaded to the Model's claim, resumed, and served from what was kept when the hub
   is down), loads them, and answers OpenAI's routes. It reads and writes no Kubernetes
   object and holds no bus connection; flags are the whole of its configuration.
2. **llama.cpp is called through yzma, as a dependency.** `pkg/inference/llama` is the
   only package that imports the binding (`TestOnlyTheBindingImportsYzma`), and it is
   the backend the two loops below are written against. llama.cpp's shared libraries are
   opened from a directory at run time; nothing is linked, and the binary stays pure Go.
   yzma's version and llama.cpp's build move together (v1.36.0 with b13368).
3. **One goroutine owns the context** (`pkg/inference/engine`). A request takes the slot
   that holds the longest prefix of its prompt and decodes only what differs; every
   slot's next tokens go into one batch a tick. A recurrent model, whose sequence cannot
   be trimmed, comes back to a saved checkpoint instead.
4. **The chat side is clustarr's** (`pkg/inference/chat`, `grammar`). The model's own
   Jinja template makes the prompt; the tool-call format is read from that template
   (tags, or JSON in `<tool_call>`); a JSON schema becomes a GBNF grammar; the answer is
   parsed into reasoning, content and calls. Weights with no template get ChatML, with a
   warning, and no tools.
5. **The kind names settings, not arguments.** `spec.args` is gone; `slots`, `threads`,
   `gpuLayers`, `cpuExpertLayers`, `cpuTensors` and `lazyLoad` are fields the form shows
   and the API server validates.
6. **What a model is for is read from its weights, never declared.** A file whose
   metadata names a pooling (`<architecture>.pooling_type`: mean, cls or last) is an
   embedding model: its context is made for vectors and it answers `POST
   /v1/embeddings` (`pkg/inference/embed`). Any other writes text and answers `POST
   /v1/chat/completions`. A model answers one of the two; the other route says which,
   with a 501. A reranker is refused at load. The `Model` kind has no role field.
7. **An embedding is of a whole text.** An input longer than the model's context is
   refused, with its index, and never cut. A text's context is no longer than the model
   was trained to. Vectors are of length one. Input is text or a list of texts; token
   numbers are refused, being another vocabulary's. `dimensions` must be the model's
   own; `encoding_format` is `float` or `base64`.
8. **One image, `model`**, from scratch, with llama.cpp's libraries beside the binary:
   the CUDA build with its runtime libraries on amd64, the CPU build on arm64, and
   `model-cpu` on both.

## Consequences

- The Model form, its validation and its help are clustarr's, and so are the pod's
  logs, metrics (`clustarr_model_*`) and exit codes.
- **llama.cpp's server is no longer the reference by construction; it is by test.**
  Prompts were byte-identical to `llama-server`'s for both templates, and nomic-embed's
  vectors identical to its `--embedding` server's (cosine 1.000000). What it does that
  this does not is listed in the design (sections 14 and 15): a dozen tool formats
  against two, token-by-token streaming, `/completion`, multimodal input, reranking,
  cut vectors.
- A new tool-call format is code here: a model whose template is neither of the two
  answers in text until it is added.
- Moving llama.cpp means moving yzma with it, and rerunning the comparisons.
- An embedding model is a second `Model` with its own pod: 140 MB on CPU for
  nomic-embed-text, no GPU. One process serves one model.
- The tests that load real weights skip without the libraries and a model, which CI
  does not have; the scheduling and the HTTP side are tested against backends written
  in Go.

## Alternatives considered

- **`llama-server` in the pod**, phase 1's shape. Nothing to build, and every fault in
  Context.
- **A cgo binding** (go-llama.cpp and its kin). It links llama.cpp into the binary, so
  each GPU backend is its own build of `cmd/model`, and cgo is what this tree keeps
  out of every binary but the native ones.
- **Ollama or LocalAI in the pod.** Each is a Go server over llama.cpp with its own
  model store, API and scheduler; the manager would be configuring a second control
  plane, not a process.
- **A `role` field on the Model** (chat or embedding). The weights already say, and a
  field could say otherwise: a Model declared one and loaded as the other fails only at
  its first request. Read from the file, the two cannot disagree. A field can be added
  if a model ever serves both.
- **Embeddings from the chat model**, one pod for both. Qwen4's last-token vectors are
  not what the `cards` encoder was measured on, a context holds either logits or pooled
  vectors, and a 32 GB model would wake for a 140 MB job.
