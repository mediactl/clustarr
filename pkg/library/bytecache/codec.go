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

package bytecache

import (
	"math/rand/v2"
	"slices"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// The cache keeps each body as one zstd frame, compressed with its kind's
// dictionary once the kind has one. Measured on talos's rows (2026-12-02,
// SpeedFastest, a 128 KiB dictionary of sampled rows): MediaFiles 5.4x,
// Episodes 4.2x, Albums 5.1x (2.5x, 1.8x and 2.8x with no dictionary); an
// inflation took 5-18 us beside the 25-112 us of the JSON decode every read
// already does, and a compression 28-47 us, paid once per fill. The whole
// library (233.5 MB of stored JSON) is about 46 MB compressed.
//
// A kind's dictionary is the raw history of rows sampled from its first
// dictionaryFills fills (a reservoir, so a start that fills one series'
// episodes first still samples across what it read); frames compressed
// before it are plain zstd, which the kind's decoder reads too.
const (
	// dictionaryBytes is how much history a dictionary carries.
	dictionaryBytes = 128 << 10
	// dictionaryRows is the reservoir's size.
	dictionaryRows = 64
	// dictionaryFills is how many fills a kind samples before its
	// dictionary is built.
	dictionaryFills = 512
	// window bounds every encoder's and decoder's history, the dictionary
	// included: a row is a few KB.
	window = 256 << 10
)

type codecs struct {
	mu    sync.Mutex
	plain *codec
	kinds map[string]*kindCodec
	ids   uint32
}

// codec is one encoder and its decoder.
type codec struct {
	enc *zstd.Encoder
	dec *zstd.Decoder
}

// kindCodec is a kind's reservoir until its dictionary is built, then its
// codec.
type kindCodec struct {
	seen   int
	sample [][]byte
	built  *codec
}

func encoderOptions() []zstd.EOption {
	return []zstd.EOption{
		zstd.WithEncoderLevel(zstd.SpeedFastest),
		zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(window),
		zstd.WithLowerEncoderMem(true),
		zstd.WithEncoderCRC(false),
	}
}

func decoderOptions() []zstd.DOption {
	return []zstd.DOption{
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(window),
	}
}

func newCodec(eo []zstd.EOption, do []zstd.DOption) (*codec, error) {
	enc, err := zstd.NewWriter(nil, eo...)
	if err != nil {
		return nil, err
	}
	dec, err := zstd.NewReader(nil, do...)
	if err != nil {
		_ = enc.Close()
		return nil, err
	}
	return &codec{enc: enc, dec: dec}, nil
}

func newCodecs() *codecs {
	plain, err := newCodec(encoderOptions(), decoderOptions())
	if err != nil { // the options are constants: only a library change fails here
		panic("bytecache: zstd: " + err.Error())
	}
	return &codecs{plain: plain, kinds: map[string]*kindCodec{}}
}

// forFill is the codec a fill of kind compresses with, sampling raw for the
// kind's dictionary until it is built.
func (cs *codecs) forFill(kind string, raw []byte) *codec {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	kc := cs.kinds[kind]
	if kc == nil {
		kc = &kindCodec{}
		cs.kinds[kind] = kc
	}
	if kc.built != nil {
		return kc.built
	}
	kc.seen++
	switch {
	case len(kc.sample) < dictionaryRows:
		kc.sample = append(kc.sample, slices.Clone(raw))
	default:
		if i := rand.IntN(kc.seen); i < dictionaryRows {
			kc.sample[i] = slices.Clone(raw)
		}
	}
	if kc.seen >= dictionaryFills {
		kc.built = cs.buildLocked(kc.sample)
		kc.sample = nil
		if kc.built != nil {
			return kc.built
		}
		kc.built = cs.plain // a dictionary the library refused: plain frames for good
	}
	return cs.plain
}

// buildLocked is a codec with a dictionary of sample's rows, nil when zstd
// refuses it.
func (cs *codecs) buildLocked(sample [][]byte) *codec {
	var hist []byte
	for _, r := range sample {
		if len(hist)+len(r) > dictionaryBytes {
			continue
		}
		hist = append(hist, r...)
	}
	if len(hist) == 0 {
		return nil
	}
	cs.ids++
	c, err := newCodec(append(encoderOptions(), zstd.WithEncoderDictRaw(cs.ids, hist)),
		append(decoderOptions(), zstd.WithDecoderDictRaw(cs.ids, hist)))
	if err != nil {
		return nil
	}
	return c
}

// forRead is the codec that reads kind's frames: the kind's own once built
// (it reads the plain frames from before too), else the plain one.
func (cs *codecs) forRead(kind string) *codec {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if kc := cs.kinds[kind]; kc != nil && kc.built != nil {
		return kc.built
	}
	return cs.plain
}

// scratch holds a compression's output before it is copied to its exact
// size: an entry keeps its frame for its whole life.
var scratch = sync.Pool{New: func() any { b := make([]byte, 0, 16<<10); return &b }}

// compress is raw as one frame, exactly sized; an empty raw is kept as it
// is.
func (c *codec) compress(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	bp := scratch.Get().(*[]byte)
	out := c.enc.EncodeAll(raw, (*bp)[:0])
	frame := slices.Clone(out)
	*bp = out[:0]
	scratch.Put(bp)
	return frame
}

// decompress is the bytes frame holds; an empty frame is an empty raw.
func (c *codec) decompress(frame []byte) ([]byte, error) {
	if len(frame) == 0 {
		return frame, nil
	}
	return c.dec.DecodeAll(frame, nil)
}
