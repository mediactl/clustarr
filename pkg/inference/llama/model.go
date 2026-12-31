/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

// Package llama is a model loaded by llama.cpp, called through yzma
// (github.com/hybridgroup/yzma): Go over purego and libffi, with no cgo. It
// is the engine's Backend, the embedder's too, and the only package of this
// tree that imports yzma's binding.
//
// llama.cpp's shared libraries are found in a directory at run time; nothing
// is linked. One process loads one model.
//
// What a model is for is read from its file, never told: one whose
// metadata names a pooling (<architecture>.pooling_type: mean, cls, last)
// is an embedding model and its context is made for vectors; any other
// writes text.
package llama

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"sync"

	yzma "github.com/hybridgroup/yzma/pkg/llama"

	"github.com/mediactl/clustarr/pkg/inference/embed"
	"github.com/mediactl/clustarr/pkg/inference/engine"
)

// Options say what to load and how.
type Options struct {
	// Library is the directory that holds llama.cpp's shared libraries.
	Library string
	// Path is the model's GGUF file; the first of them when it is split.
	Path string

	// ContextTokens is the context one sequence gets; 0 is DefaultContext.
	ContextTokens int
	// Sequences is how many requests are answered at once, or for an
	// embedding model how many inputs one batch takes; 0 is one.
	Sequences int
	// BatchTokens is the most tokens decoded at once; 0 is DefaultBatch.
	BatchTokens int
	// Threads is the CPU threads used; 0 is llama.cpp's choice.
	Threads int

	// GPULayers is how many of the model's layers go to the GPU; negative
	// is all of them.
	GPULayers int
	// CPUExpertLayers keeps the expert tensors of that many first layers of
	// a mixture-of-experts model in host memory (llama.cpp's --n-cpu-moe).
	CPUExpertLayers int
	// CPUTensors keeps the tensors matching these patterns in host memory
	// (llama.cpp's --override-tensor <pattern>=CPU).
	CPUTensors []string
	// Lazy is how tensors an architecture marks for it are read: "off"
	// reads them, and every other tensor, whole at load with the file not
	// mapped; "on" reads their rows on demand, "auto" is on for those over
	// 4 GiB. Empty is llama.cpp's default.
	Lazy string

	// Log receives llama.cpp's own log lines; nil drops them.
	Log func(level Level, line string)
}

const (
	// DefaultContext is the context a sequence gets when none is asked for.
	// A model's own figure is what it was trained to, which for a recent
	// model is a million tokens and more memory than a card has.
	DefaultContext = 8192
	// DefaultBatch is the most tokens decoded at once when none is set.
	DefaultBatch = 2048
)

// partial asks llama.cpp for the part of a sequence's state that cannot be
// trimmed in place (a recurrent state), and not its attention cache
// (LLAMA_STATE_SEQ_FLAGS_PARTIAL_ONLY).
const partial = 1

// Model is a loaded model and its context. It is an engine.Backend.
type Model struct {
	model yzma.Model
	ctx   yzma.Context
	vocab yzma.Vocab
	mem   yzma.Memory
	batch yzma.Batch

	contextTokens int
	batchTokens   int
	sequences     int
	snapshots     bool

	// pooling is how the file says a text's tokens become one vector; none
	// for a model that writes text.
	pooling yzma.PoolingType
	// dims is the length of that vector.
	dims int
	// encodes says the model is an encoder alone, which llama.cpp runs
	// through another call than a decoder.
	encodes bool
}

var (
	_ engine.Backend = (*Model)(nil)
	_ embed.Backend  = (*Model)(nil)
)

// ErrReranker is a model whose file says it scores a pair of texts. Nothing
// here asks one.
var ErrReranker = errors.New("llama: the model is a reranker, which is not served")

var (
	loadOnce sync.Once
	errLoad  error
)

// library loads llama.cpp's libraries, once for the process.
func library(dir string, log func(Level, string)) error {
	loadOnce.Do(func() {
		if err := yzma.Load(dir); err != nil {
			errLoad = fmt.Errorf("llama: loading the libraries in %q: %w", dir, err)
			return
		}
		logTo(log)
		if err := yzma.Init(); err != nil {
			errLoad = fmt.Errorf("llama: starting the backends in %q: %w", dir, err)
		}
	})
	return errLoad
}

// Load loads the libraries and the model, and makes its context.
func Load(o Options) (*Model, error) {
	if err := library(o.Library, o.Log); err != nil {
		return nil, err
	}
	mp := yzma.ModelDefaultParams()
	mp.NGpuLayers = int32(o.GPULayers)
	if o.GPULayers < 0 {
		// llama.cpp's own word for "all of them".
		mp.NGpuLayers = 999
	}
	switch o.Lazy {
	case "":
	case "off":
		// Without the file mapped: a mapped tensor kept in host memory is
		// read from the disk by the first request that touches it, after
		// the model said it was ready.
		mp.LazyMode, mp.LoadMode = yzma.LazyModeOff, yzma.LoadModeNone
	case "auto":
		mp.LazyMode = yzma.LazyModeAuto
	case "on":
		mp.LazyMode = yzma.LazyModeOn
	default:
		return nil, fmt.Errorf("llama: lazy %q is not off, auto or on", o.Lazy)
	}
	var overrides []yzma.TensorBuftOverride
	for i := range o.CPUExpertLayers {
		overrides = append(overrides, yzma.NewTensorBuftBlockOverride(i))
	}
	for _, p := range o.CPUTensors {
		overrides = append(overrides, yzma.NewTensorBuftOverride(p))
	}
	if len(overrides) > 0 {
		// llama.cpp reads the list to an entry with no pattern, and reads
		// it at the load, not here.
		overrides = append(overrides, yzma.TensorBuftOverride{})
		if limit := int(yzma.MaxTensorBuftOverrides()); len(overrides) > limit {
			return nil, fmt.Errorf("llama: %d tensor placements, and llama.cpp takes %d", len(overrides)-1, limit-1)
		}
		if err := mp.SetTensorBufOverrides(overrides); err != nil {
			return nil, fmt.Errorf("llama: the tensor placements: %w", err)
		}
	}

	model, err := yzma.ModelLoadFromFile(o.Path, mp)
	runtime.KeepAlive(overrides)
	if err != nil {
		return nil, fmt.Errorf("llama: loading %q: %w", o.Path, err)
	}
	m := &Model{
		model:         model,
		vocab:         yzma.ModelGetVocab(model),
		contextTokens: o.ContextTokens,
		batchTokens:   o.BatchTokens,
		sequences:     max(o.Sequences, 1),
		snapshots:     yzma.ModelIsRecurrent(model) || yzma.ModelIsHybrid(model),
	}
	if m.contextTokens <= 0 {
		m.contextTokens = DefaultContext
	}
	if m.batchTokens <= 0 {
		m.batchTokens = DefaultBatch
	}
	m.batchTokens = min(m.batchTokens, m.contextTokens)
	if m.pooling, err = pooling(model); err != nil {
		_ = yzma.ModelFree(model)
		return nil, fmt.Errorf("llama: %q: %w", o.Path, err)
	}

	cp := yzma.ContextDefaultParams()
	if m.Embeddings() {
		m.encodes = yzma.ModelHasEncoder(model) && !yzma.ModelHasDecoder(model)
		if m.dims = int(yzma.ModelNEmbdOut(model)); m.dims <= 0 {
			m.dims = int(yzma.ModelNEmbd(model))
		}
		// Past what it was trained to, an encoder has no positions to give
		// a token.
		if trained := int(yzma.ModelNCtxTrain(model)); trained > 0 {
			m.contextTokens = min(m.contextTokens, trained)
		}
		// A pooled vector is of a whole text: llama.cpp wants every token
		// of a sequence in one physical batch, so a batch is a context's
		// length, and the physical one the logical.
		m.batchTokens = m.contextTokens
		cp.Embeddings = 1
		cp.NUbatch = uint32(m.batchTokens)
	}
	// Each sequence its own share of the context, so one long conversation
	// cannot take another's room.
	cp.NCtx = uint32(m.contextTokens * m.sequences)
	cp.NSeqMax = uint32(m.sequences)
	cp.KVUnified = 0
	cp.NBatch = uint32(m.batchTokens)
	if o.Threads > 0 {
		cp.NThreads, cp.NThreadsBatch = int32(o.Threads), int32(o.Threads)
	}
	ctx, err := yzma.InitFromModel(model, cp)
	if err != nil {
		_ = yzma.ModelFree(model)
		return nil, fmt.Errorf("llama: the context for %q: %w", o.Path, err)
	}
	m.ctx = ctx
	// llama.cpp rounds a context to what it can use; what it made is the
	// figure to keep to.
	m.contextTokens = int(yzma.NCtxSeq(ctx))
	m.batchTokens = min(m.batchTokens, int(yzma.NBatch(ctx)))
	if m.Embeddings() {
		m.batchTokens = min(m.batchTokens, int(yzma.NUBatch(ctx)))
		m.contextTokens = min(m.contextTokens, m.batchTokens)
	}
	if m.mem, err = yzma.GetMemory(ctx); err != nil {
		m.Close()
		return nil, fmt.Errorf("llama: the context's memory: %w", err)
	}
	m.batch = yzma.BatchInit(int32(m.batchTokens), 0, 1)
	return m, nil
}

// Close frees the context and the model. Nothing may use m after it.
func (m *Model) Close() {
	if m.batch.NTokens >= 0 && m.batch.Token != nil {
		_ = yzma.BatchFree(m.batch)
		m.batch = yzma.Batch{}
	}
	if m.ctx != 0 {
		_ = yzma.Free(m.ctx)
		m.ctx = 0
	}
	if m.model != 0 {
		_ = yzma.ModelFree(m.model)
		m.model = 0
	}
}

// Tokenize is engine.Backend's.
func (m *Model) Tokenize(text string) []engine.Token {
	toks := yzma.Tokenize(m.vocab, text, true, true)
	out := make([]engine.Token, len(toks))
	for i, t := range toks {
		out[i] = engine.Token(t)
	}
	return out
}

// Piece is engine.Backend's. A token llama.cpp marks as a control token is
// written out as its text, so that a tag a template uses is seen in the
// answer whichever way the vocabulary classes it.
func (m *Model) Piece(t engine.Token) []byte {
	buf := make([]byte, 64)
	n := yzma.TokenToPiece(m.vocab, yzma.Token(t), buf, 0, true)
	if n < 0 {
		buf = make([]byte, -n)
		n = yzma.TokenToPiece(m.vocab, yzma.Token(t), buf, 0, true)
	}
	if n <= 0 {
		return nil
	}
	return buf[:n]
}

// EndOfGeneration is engine.Backend's.
func (m *Model) EndOfGeneration(t engine.Token) bool {
	return yzma.VocabIsEOG(m.vocab, yzma.Token(t))
}

// ContextTokens is engine.Backend's.
func (m *Model) ContextTokens() int { return m.contextTokens }

// BatchTokens is engine.Backend's.
func (m *Model) BatchTokens() int { return m.batchTokens }

// Sequences is engine.Backend's.
func (m *Model) Sequences() int { return m.sequences }

// Clear is engine.Backend's.
func (m *Model) Clear() { _ = m.batch.Clear() }

// Add is engine.Backend's.
func (m *Model) Add(t engine.Token, pos, seq int, output bool) {
	// The engine never packs past BatchTokens, which is the batch's size.
	_ = m.batch.Add(yzma.Token(t), yzma.Pos(pos), []yzma.SeqId{yzma.SeqId(seq)}, output)
}

// ErrNoRoom is a decode llama.cpp refused for want of room in the context.
var ErrNoRoom = errors.New("llama: no room left in the context")

// Decode is engine.Backend's, and embed.Backend's.
func (m *Model) Decode() error {
	run := yzma.Decode
	if m.encodes {
		run = yzma.Encode
	}
	rc, err := run(m.ctx, m.batch)
	switch {
	case err != nil:
		return fmt.Errorf("llama: decode: %w", err)
	case rc == 0:
		return nil
	case rc == 1:
		return ErrNoRoom
	default:
		return fmt.Errorf("llama: decode failed (%d)", rc)
	}
}

// Warm runs a full batch and then a single token, and forgets them. A GPU's
// driver compiles a kernel the first time it runs, which can take minutes,
// and a prompt and the tokens after it do not run the same ones: this is that
// first time, before anyone is told the model is ready. Nothing else may use
// m meanwhile.
func (m *Model) Warm() error {
	toks := m.Tokenize("a")
	if len(toks) == 0 {
		return errors.New("llama: warming: the vocabulary has no token for a letter")
	}
	tok := toks[len(toks)-1]
	defer func() { m.Clear(); m.Reset(0) }()
	// Room is left for the single token.
	n := max(min(m.batchTokens, m.contextTokens-1), 1)
	m.Clear()
	for i := range n {
		m.Add(tok, i, 0, m.Embeddings() || i == n-1)
	}
	if err := m.Decode(); err != nil {
		return fmt.Errorf("llama: warming with %d tokens: %w", n, err)
	}
	if m.Embeddings() {
		return nil
	}
	m.Clear()
	m.Add(tok, n, 0, true)
	if err := m.Decode(); err != nil {
		return fmt.Errorf("llama: warming with one token: %w", err)
	}
	return nil
}

// Remove is engine.Backend's.
func (m *Model) Remove(seq, from int) bool {
	ok, err := yzma.MemorySeqRm(m.mem, yzma.SeqId(seq), yzma.Pos(from), -1)
	return ok && err == nil
}

// Reset is engine.Backend's, and embed.Backend's. An encoder keeps nothing
// of a sequence, and has no memory to forget it from.
func (m *Model) Reset(seq int) {
	if m.mem == 0 {
		return
	}
	_, _ = yzma.MemorySeqRm(m.mem, yzma.SeqId(seq), -1, -1)
}

// pooling reads how the file says its tokens become one vector. A file that
// does not say is a model that writes text.
func pooling(model yzma.Model) (yzma.PoolingType, error) {
	arch, _ := yzma.ModelMetaValStr(model, "general.architecture")
	raw, ok := yzma.ModelMetaValStr(model, arch+".pooling_type")
	if !ok {
		return yzma.PoolingTypeNone, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return yzma.PoolingTypeNone, fmt.Errorf("its pooling type %q is not a number", raw)
	}
	switch p := yzma.PoolingType(n); p {
	case yzma.PoolingTypeNone, yzma.PoolingTypeMean, yzma.PoolingTypeCLS, yzma.PoolingTypeLast:
		return p, nil
	case yzma.PoolingTypeRank:
		return p, ErrReranker
	default:
		return yzma.PoolingTypeNone, fmt.Errorf("its pooling type %d is none llama.cpp names", n)
	}
}

// Embeddings says the model is an embedding model: it is asked for
// vectors through pkg/inference/embed, and writes no text.
func (m *Model) Embeddings() bool { return m.pooling != yzma.PoolingTypeNone }

// Dimensions is embed.Backend's; 0 for a model that writes text.
func (m *Model) Dimensions() int { return m.dims }

// Vector is embed.Backend's. llama.cpp's own is its context's, good until
// the next decode, so what is returned is a copy.
func (m *Model) Vector(seq int) []float32 {
	v, err := yzma.GetEmbeddingsSeq(m.ctx, yzma.SeqId(seq), int32(m.dims))
	if err != nil {
		return nil
	}
	return slices.Clone(v)
}

// Snapshots is engine.Backend's: a model with a recurrent state, alone or
// beside attention, cannot have its sequence's tail removed.
func (m *Model) Snapshots() bool { return m.snapshots }

// Save is engine.Backend's.
func (m *Model) Save(seq int) []byte {
	size := yzma.StateSeqGetSizeExt(m.ctx, yzma.SeqId(seq), partial)
	if size == 0 {
		return nil
	}
	buf := make([]byte, size)
	n := yzma.StateSeqGetDataExt(m.ctx, buf, yzma.SeqId(seq), partial)
	if n == 0 {
		return nil
	}
	return buf[:n]
}

// Restore is engine.Backend's.
func (m *Model) Restore(seq int, state []byte) bool {
	return yzma.StateSeqSetDataExt(m.ctx, state, yzma.SeqId(seq), partial) != 0
}

// Sampler is engine.Backend's.
func (m *Model) Sampler(s engine.Sampling) (engine.Sampler, error) {
	sm := &sampler{ctx: m.ctx, vocab: int(yzma.VocabNTokens(m.vocab))}
	if s.Grammar != "" {
		if len(s.Triggers) > 0 {
			sm.grammar = yzma.SamplerInitGrammarLazyPatterns(m.vocab, s.Grammar, "root", s.Triggers, nil)
		} else {
			sm.grammar = yzma.SamplerInitGrammar(m.vocab, s.Grammar, "root")
		}
		if sm.grammar == 0 {
			return nil, ErrGrammar
		}
	}
	chain := yzma.SamplerChainInit(yzma.SamplerChainDefaultParams())
	sm.chain = chain
	if s.PresencePenalty != 0 || s.FrequencyPenalty != 0 {
		yzma.SamplerChainAdd(chain, yzma.SamplerInitPenalties(int32(sm.vocab), penaltyWindow, 1, s.FrequencyPenalty, s.PresencePenalty))
	}
	if s.Temperature <= 0 {
		yzma.SamplerChainAdd(chain, yzma.SamplerInitGreedy())
		return sm, nil
	}
	if s.TopK > 0 {
		yzma.SamplerChainAdd(chain, yzma.SamplerInitTopK(s.TopK))
	}
	if s.TopP > 0 && s.TopP < 1 {
		yzma.SamplerChainAdd(chain, yzma.SamplerInitTopP(s.TopP, 1))
	}
	if s.MinP > 0 {
		yzma.SamplerChainAdd(chain, yzma.SamplerInitMinP(s.MinP, 1))
	}
	yzma.SamplerChainAdd(chain, yzma.SamplerInitTemp(s.Temperature))
	yzma.SamplerChainAdd(chain, yzma.SamplerInitDist(s.Seed))
	return sm, nil
}

// penaltyWindow is how many of the last tokens a penalty counts over,
// llama.cpp's default.
const penaltyWindow = 64

// ErrGrammar is a grammar llama.cpp could not read.
var ErrGrammar = errors.New("llama: the grammar does not parse")

// sampler picks a request's tokens: a chain of llama.cpp's samplers, and
// beside it the grammar, when there is one.
type sampler struct {
	chain   yzma.Sampler
	grammar yzma.Sampler
	ctx     yzma.Context
	vocab   int
	// cur is the candidates of the token being picked and one the
	// candidate asked of the grammar; both are this sampler's own, kept
	// for its life, since llama.cpp is handed their addresses.
	cur  []yzma.TokenData
	arr  yzma.TokenDataArray
	one  yzma.TokenData
	only yzma.TokenDataArray
}

// Sample picks the token after the one at output. With a grammar it picks
// as if there were none and asks the grammar of that one token; only a
// token the grammar refuses has it read every candidate, which is a walk
// of the whole vocabulary through the grammar, before the pick is made
// again. It is llama.cpp's own order, for the same reason: a grammar mostly
// agrees with the model it holds.
func (s *sampler) Sample(output int) engine.Token {
	if s.grammar == 0 {
		return engine.Token(yzma.SamplerSample(s.chain, s.ctx, int32(output)))
	}
	t := s.pick(output, false)
	if t >= 0 && !s.allows(t) {
		t = s.pick(output, true)
	}
	if t < 0 {
		return engine.Token(t)
	}
	yzma.SamplerAccept(s.grammar, t)
	yzma.SamplerAccept(s.chain, t)
	return engine.Token(t)
}

// pick runs the chain over the candidates at output, the grammar first
// when held is set.
func (s *sampler) pick(output int, held bool) yzma.Token {
	logits, err := yzma.GetLogitsIth(s.ctx, int32(output), s.vocab)
	if err != nil || len(logits) < s.vocab {
		return yzma.TokenNull
	}
	if s.cur == nil {
		s.cur = make([]yzma.TokenData, s.vocab)
	}
	for i := range s.cur {
		s.cur[i] = yzma.TokenData{Id: yzma.Token(i), Logit: logits[i]}
	}
	s.arr = yzma.TokenDataArray{Data: &s.cur[0], Size: uint64(s.vocab), Selected: -1}
	if held {
		yzma.SamplerApply(s.grammar, &s.arr)
	}
	yzma.SamplerApply(s.chain, &s.arr)
	if s.arr.Selected < 0 || s.arr.Selected >= int64(s.arr.Size) {
		return yzma.TokenNull
	}
	return s.cur[s.arr.Selected].Id
}

// allows asks the grammar of one token: it leaves the logit of one it
// allows.
func (s *sampler) allows(t yzma.Token) bool {
	s.one = yzma.TokenData{Id: t, Logit: 1}
	s.only = yzma.TokenDataArray{Data: &s.one, Size: 1, Selected: -1}
	yzma.SamplerApply(s.grammar, &s.only)
	return !math.IsInf(float64(s.one.Logit), -1)
}

func (s *sampler) Close() {
	if s.chain != 0 {
		yzma.SamplerFree(s.chain)
		s.chain = 0
	}
	if s.grammar != 0 {
		yzma.SamplerFree(s.grammar)
		s.grammar = 0
	}
}

// Info is what a loaded model says of itself.
type Info struct {
	// Description is llama.cpp's one line: architecture, size, quantisation.
	Description  string
	Architecture string
	Parameters   uint64
	Bytes        uint64
	// TrainedContext is the context the model was trained to.
	TrainedContext int
	// ContextTokens is the context each sequence has here.
	ContextTokens int
	Sequences     int
	// Recurrent says its sequences cannot be trimmed in place.
	Recurrent bool
	// GPU says llama.cpp was built with a backend that can take layers.
	GPU bool
	// Pooling is how an embedding model makes one vector of a text (mean,
	// cls, last); empty for a model that writes text.
	Pooling string
	// Dimensions is the length of an embedding model's vector.
	Dimensions int
}

// Info describes the loaded model.
func (m *Model) Info() Info {
	arch, _ := m.Meta("general.architecture")
	return Info{
		Description: yzma.ModelDesc(m.model), Architecture: arch,
		Parameters: yzma.ModelNParams(m.model), Bytes: yzma.ModelSize(m.model),
		TrainedContext: int(yzma.ModelNCtxTrain(m.model)), ContextTokens: m.contextTokens, Sequences: m.sequences,
		Recurrent: m.snapshots, GPU: yzma.SupportsGpuOffload(),
		Pooling: poolingNames[m.pooling], Dimensions: m.dims,
	}
}

var poolingNames = map[yzma.PoolingType]string{
	yzma.PoolingTypeMean: "mean", yzma.PoolingTypeCLS: "cls", yzma.PoolingTypeLast: "last",
}

// Meta is a value of the model file's metadata, as text.
func (m *Model) Meta(key string) (string, bool) {
	return yzma.ModelMetaValStr(m.model, key)
}

// Template is the model's own chat template, a Jinja source; empty when the
// file carries none.
func (m *Model) Template() string {
	return yzma.ModelChatTemplate(m.model, "")
}

// AddsBOS says the tokenizer puts the token that begins a document before a
// prompt itself.
func (m *Model) AddsBOS() bool { return yzma.VocabGetAddBOS(m.vocab) }

// BOS and EOS are the texts of the tokens that begin and end a document,
// which some templates write; empty where the vocabulary has none.
func (m *Model) BOS() string { return m.tokenText(yzma.VocabBOS(m.vocab)) }

// EOS is BOS's counterpart.
func (m *Model) EOS() string { return m.tokenText(yzma.VocabEOS(m.vocab)) }

func (m *Model) tokenText(t yzma.Token) string {
	if t < 0 {
		return ""
	}
	return yzma.VocabGetText(m.vocab, t)
}

// Defaults are the sampling settings the model file recommends, over what
// llama.cpp would use without them.
func (m *Model) Defaults() engine.Sampling {
	s := engine.Sampling{Temperature: 0.8, TopK: 40, TopP: 0.95, MinP: 0.05}
	if v, ok := m.metaFloat("general.sampling.temp"); ok {
		s.Temperature = v
	}
	if v, ok := m.metaFloat("general.sampling.top_p"); ok {
		s.TopP = v
	}
	if v, ok := m.metaFloat("general.sampling.min_p"); ok {
		s.MinP = v
	}
	if v, ok := m.metaFloat("general.sampling.top_k"); ok {
		s.TopK = int32(v)
	}
	return s
}

func (m *Model) metaFloat(key string) (float32, bool) {
	v, ok := m.Meta(key)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 32)
	if err != nil {
		return 0, false
	}
	return float32(f), true
}
