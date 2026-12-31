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

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
)

// engineLine is what the stub read of the argument line the model
// controller wrote: llama-server's own flags, whose single-dash words
// (-hf, -m) cobra's parser would take for shorthands, so the line is read
// by hand.
type engineLine struct {
	Host, Port, Alias, Source string
	// Args is the whole line as it arrived.
	Args []string
}

func parseEngineLine(args []string) engineLine {
	l := engineLine{Host: "127.0.0.1", Port: "8080", Args: args}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--host":
			l.Host = args[i+1]
		case "--port":
			l.Port = args[i+1]
		case "--alias":
			l.Alias = args[i+1]
		case "-hf", "-m":
			l.Source = args[i] + " " + args[i+1]
		}
	}
	return l
}

// newEngineStubCommand stands in for llama.cpp's llama-server in a Model's
// pod (ADR-0035): it takes the engine's argument line as the model
// controller writes it, answers /health once it listens, as the engine
// does once its model is loaded, and answers chat as the llm stub does.
// GET /_stub/line is the line it was started with.
func newEngineStubCommand() *cobra.Command {
	return &cobra.Command{
		Use:                "engine-stub",
		Short:              "Stand in for llama-server in a Model's pod: llama-server's argument line, /health and the fixture chat server",
		DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, args []string) error {
			logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
			line := parseEngineLine(args)
			mux := http.NewServeMux()
			mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"status":"ok"}`)
			})
			mux.HandleFunc("GET /_stub/line", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(line)
			})
			mux.Handle("/", llmstub.NewHandler(logger))
			addr := net.JoinHostPort(line.Host, line.Port)
			logger.Info("engine-stub: listening", "addr", addr, "alias", line.Alias, "source", line.Source)
			srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
}
