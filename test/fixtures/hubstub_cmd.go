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
// reach nothing outside the cluster: repositories of one GGUF file each,
// answered as the hub answers the two requests a Model's engine makes of it
// (pkg/inference/hub): the manifest that names a repository's file for a
// quantization, and the file, with ranges. GET /_stub/requests?repo=<owner>/<name>
// is how many of each it has answered for that repository (for all of them,
// with no repo), so a test can tell a model woken on the weights it kept
// from one that downloaded them again.
func newHubStubCommand() *cobra.Command {
	var (
		addr  string
		repos []string
		files []string
	)
	cmd := &cobra.Command{
		Use:   "hub-stub",
		Short: "Serve GGUF files as Hugging Face repositories on --addr",
		RunE: func(_ *cobra.Command, _ []string) error {
			logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
			if len(repos) != len(files) {
				return fmt.Errorf("hub-stub: %d --repo and %d --file: each repository has its file", len(repos), len(files))
			}
			h, err := newHubStub(repos, files, logger)
			if err != nil {
				return err
			}
			logger.Info("hub-stub: listening", "addr", addr, "repos", repos, "files", files)
			srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&addr, "addr", ":8080", "listen address")
	cmd.Flags().StringArrayVar(&repos, "repo", []string{"clustarr/e2e-model", "clustarr/e2e-embed"},
		"a repository, <owner>/<name>; repeatable, each with the --file at the same place")
	cmd.Flags().StringArrayVar(&files, "file", []string{"/fixtures/models/stories260K.gguf", "/fixtures/models/bge-micro-v2.Q4_K_M.gguf"},
		"a repository's GGUF file; repeatable")
	return cmd
}

// hubCounts is what the stub has answered for one repository.
type hubCounts struct{ manifests, downloads atomic.Int64 }

func newHubStub(repos, files []string, logger *slog.Logger) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	counts := map[string]*hubCounts{}
	for i, repo := range repos {
		n := &hubCounts{}
		counts[repo] = n
		if err := serveRepository(mux, repo, files[i], n, logger); err != nil {
			return nil, err
		}
	}
	mux.HandleFunc("GET /_stub/requests", func(w http.ResponseWriter, r *http.Request) {
		var manifests, downloads int64
		for repo, n := range counts {
			if want := r.URL.Query().Get("repo"); want == "" || want == repo {
				manifests += n.manifests.Load()
				downloads += n.downloads.Load()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int64{"manifests": manifests, "downloads": downloads})
	})
	return mux, nil
}

// serveRepository answers for repo with file.
func serveRepository(mux *http.ServeMux, repo, file string, n *hubCounts, logger *slog.Logger) error {
	f, err := os.Open(file) //nolint:gosec // a fixture's own flag
	if err != nil {
		return fmt.Errorf("hub-stub: %w", err)
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	if err != nil {
		return fmt.Errorf("hub-stub: %w", err)
	}
	name := path.Base(file)

	mux.HandleFunc("GET /v2/"+repo+"/manifests/{tag}", func(w http.ResponseWriter, r *http.Request) {
		n.manifests.Add(1)
		logger.InfoContext(r.Context(), "hub-stub: manifest", "repo", repo, "tag", r.PathValue("tag"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ggufFile": map[string]any{
			"rfilename": name, "size": size,
			"lfs": map[string]any{"sha256": hex.EncodeToString(sum.Sum(nil)), "size": size},
		}})
	})
	mux.HandleFunc("GET /"+repo+"/resolve/main/"+name, func(w http.ResponseWriter, r *http.Request) {
		n.downloads.Add(1)
		logger.InfoContext(r.Context(), "hub-stub: file", "repo", repo, "range", r.Header.Get("Range"))
		http.ServeFile(w, r, file)
	})
	return nil
}
