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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
)

// newHubStubCommand stands in for huggingface.co in the e2e rig, whose pods
// reach nothing outside the cluster: one repository holding one GGUF file,
// answered as the hub answers the two requests a Model's engine makes of it
// (pkg/inference/hub): the manifest that names a repository's file for a
// quantization, and the file, with ranges. GET /_stub/requests is how many
// of each it has answered, so a test can tell a model woken on the weights
// it kept from one that downloaded them again.
func newHubStubCommand() *cobra.Command {
	var addr, repo, file string
	cmd := &cobra.Command{
		Use:   "hub-stub",
		Short: "Serve one GGUF file as a Hugging Face repository on --addr",
		RunE: func(_ *cobra.Command, _ []string) error {
			logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
			h, err := newHubStub(repo, file, logger)
			if err != nil {
				return err
			}
			logger.Info("hub-stub: listening", "addr", addr, "repo", repo, "file", file)
			srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "addr", ":8080", "listen address")
	cmd.Flags().StringVar(&repo, "repo", "clustarr/e2e-model", "the repository the file is served as, <owner>/<name>")
	cmd.Flags().StringVar(&file, "file", "/fixtures/models/stories260K.gguf", "the GGUF file")
	return cmd
}

// newHubStub is the stub's handler. The file is hashed once: the hub gives
// a file's SHA-256 with its name.
func newHubStub(repo, file string, logger *slog.Logger) (http.Handler, error) {
	f, err := os.Open(file) //nolint:gosec // a fixture's own flag
	if err != nil {
		return nil, fmt.Errorf("hub-stub: %w", err)
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	if err != nil {
		return nil, fmt.Errorf("hub-stub: %w", err)
	}
	name := path.Base(file)
	var manifests, downloads atomic.Int64

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /v2/"+repo+"/manifests/{tag}", func(w http.ResponseWriter, r *http.Request) {
		manifests.Add(1)
		logger.InfoContext(r.Context(), "hub-stub: manifest", "tag", r.PathValue("tag"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ggufFile": map[string]any{
			"rfilename": name, "size": size,
			"lfs": map[string]any{"sha256": hex.EncodeToString(sum.Sum(nil)), "size": size},
		}})
	})
	mux.HandleFunc("GET /"+repo+"/resolve/main/"+name, func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		logger.InfoContext(r.Context(), "hub-stub: file", "range", r.Header.Get("Range"))
		http.ServeFile(w, r, file)
	})
	mux.HandleFunc("GET /_stub/requests", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int64{"manifests": manifests.Load(), "downloads": downloads.Load()})
	})
	return mux, nil
}
