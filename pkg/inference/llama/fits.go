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

package llama

import (
	"math"

	yzma "github.com/hybridgroup/yzma/pkg/llama"

	"github.com/mediactl/clustarr/pkg/inference/engine"
)

// Fits says whether a grammar lets the model write text and end there, by
// llama.cpp's own reading of both: the question a grammar's author has of
// it, answered without running the model. With triggers the grammar is
// lazy, as a Sampler's is.
func (m *Model) Fits(s engine.Sampling, text string) (bool, error) {
	var g yzma.Sampler
	if len(s.Triggers) > 0 {
		g = yzma.SamplerInitGrammarLazyPatterns(m.vocab, s.Grammar, "root", s.Triggers, nil)
	} else {
		g = yzma.SamplerInitGrammar(m.vocab, s.Grammar, "root")
	}
	if g == 0 {
		return false, ErrGrammar
	}
	defer yzma.SamplerFree(g)
	allowed := func(t yzma.Token) bool {
		// One candidate: the grammar leaves its logit, or sinks it.
		one := &yzma.TokenData{Id: t}
		yzma.SamplerApply(g, &yzma.TokenDataArray{Data: one, Size: 1, Selected: -1})
		return !math.IsInf(float64(one.Logit), -1)
	}
	for _, t := range yzma.Tokenize(m.vocab, text, false, true) {
		if !allowed(t) {
			return false, nil
		}
		yzma.SamplerAccept(g, t)
	}
	end := yzma.VocabEOT(m.vocab)
	if end < 0 {
		end = yzma.VocabEOS(m.vocab)
	}
	return allowed(end), nil
}
