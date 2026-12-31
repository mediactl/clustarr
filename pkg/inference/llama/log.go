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
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	yzma "github.com/hybridgroup/yzma/pkg/llama"
)

// Level is the weight llama.cpp gives a log line.
type Level int

// llama.cpp's levels (ggml_log_level).
const (
	LevelNone Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
	// levelCont continues the line before it.
	levelCont
)

var (
	logMu   sync.Mutex
	logSink func(Level, string)
	logLine strings.Builder
	logLast = LevelInfo
	logCB   uintptr
)

// logTo sends llama.cpp's log to sink, a whole line at a time; a nil sink
// drops it. llama.cpp writes a line in pieces, the later ones marked as
// continuing the first.
func logTo(sink func(Level, string)) {
	if sink == nil {
		yzma.LogSet(yzma.LogSilent())
		return
	}
	logMu.Lock()
	logSink = sink
	logMu.Unlock()
	if logCB == 0 {
		logCB = purego.NewCallback(func(level int32, text, _ uintptr) uintptr {
			logWrite(Level(level), cString(text))
			return 0
		})
	}
	yzma.LogSet(logCB)
}

func logWrite(level Level, text string) {
	logMu.Lock()
	defer logMu.Unlock()
	if level != levelCont {
		logLast = level
	}
	for {
		line, rest, whole := strings.Cut(text, "\n")
		logLine.WriteString(line)
		if !whole {
			return
		}
		if s := strings.TrimRight(logLine.String(), " \t\r"); s != "" && logSink != nil {
			logSink(logLast, s)
		}
		logLine.Reset()
		text = rest
	}
}

// cString is the text at a C string's address.
func cString(p uintptr) string {
	if p == 0 {
		return ""
	}
	// The address is llama.cpp's own buffer, alive for the callback's
	// length; it is read here and not kept.
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&p))
	n := 0
	for *(*byte)(unsafe.Add(ptr, n)) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(ptr), n))
}
