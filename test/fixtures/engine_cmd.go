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
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/spf13/cobra"

	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
)

// engineLoads is how long the stand-in takes to answer, as an engine that
// loads its weights does: a scenario then sees its Model Waking.
const engineLoads = 5 * time.Second

// newEngineCommand is a Model's engine with llm-stub's scripted answers, for a
// scenario whose subject is what an answer is used for: the weights the rig
// has room for write no recommendation. It is started as the model controller
// starts the real one, with cmd/model's arguments, and reads its address
// alone.
func newEngineCommand() *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:                "model",
		SilenceUsage:       true,
		SilenceErrors:      true,
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		RunE: func(_ *cobra.Command, args []string) error {
			logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
			logger.Info("engine stub: loading", "addr", addr)
			time.Sleep(engineLoads)
			srv := &http.Server{Addr: addr, Handler: llmstub.NewHandler(logger), ReadHeaderTimeout: 10 * time.Second}
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "bind-address", ":8080", "listen address")
	return cmd
}
