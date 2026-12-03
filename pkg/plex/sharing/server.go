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

package sharing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Server is the Plex server itself, asked what any Plex client may ask:
// its identity and its libraries with their content ratings and labels.
type Server struct {
	// BaseURL is the server's address (cluster-plex's Plex Service);
	// required.
	BaseURL string
	// Token is the server's token, read per call.
	Token func(ctx context.Context) (string, error)
	// HTTP is nil for a client with a 30 s timeout.
	HTTP *http.Client
}

// Identity is GET /: the server's machineIdentifier and friendlyName.
type Identity struct {
	MachineID string
	Name      string
}

// Library is one of the server's sections with the content ratings and
// labels its items carry. ID is plex.tv's id of the section, which World
// fills; Plex's own key is Key.
type Library struct {
	Key     string
	ID      int64
	Title   string
	Type    string
	Ratings []string
	Labels  []string
}

type directory struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

type container struct {
	MediaContainer struct {
		MachineIdentifier string      `json:"machineIdentifier"`
		FriendlyName      string      `json:"friendlyName"`
		Directory         []directory `json:"Directory"`
	} `json:"MediaContainer"`
}

// Identity reads GET /.
func (s *Server) Identity(ctx context.Context) (Identity, error) {
	var c container
	if err := s.get(ctx, "/", &c); err != nil {
		return Identity{}, err
	}
	if c.MediaContainer.MachineIdentifier == "" {
		return Identity{}, errors.New("plex: / names no machineIdentifier")
	}
	return Identity{MachineID: c.MediaContainer.MachineIdentifier, Name: c.MediaContainer.FriendlyName}, nil
}

// Catalog is every section with its tag lists: a movie or show section's
// /contentRating and /label, a music section's /label. Plex filters music
// by labels only.
func (s *Server) Catalog(ctx context.Context) ([]Library, error) {
	var c container
	if err := s.get(ctx, "/library/sections", &c); err != nil {
		return nil, err
	}
	out := make([]Library, 0, len(c.MediaContainer.Directory))
	for _, d := range c.MediaContainer.Directory {
		lib := Library{Key: d.Key, Title: d.Title, Type: d.Type}
		base := "/library/sections/" + url.PathEscape(d.Key)
		var err error
		switch d.Type {
		case "movie", "show":
			if lib.Ratings, err = s.titles(ctx, base+"/contentRating"); err != nil {
				return nil, err
			}
			fallthrough
		case "artist":
			if lib.Labels, err = s.titles(ctx, base+"/label"); err != nil {
				return nil, err
			}
		}
		out = append(out, lib)
	}
	return out, nil
}

// titles are a tag path's Directory titles, sorted.
func (s *Server) titles(ctx context.Context, path string) ([]string, error) {
	var c container
	if err := s.get(ctx, path, &c); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(c.MediaContainer.Directory))
	for _, d := range c.MediaContainer.Directory {
		if d.Title != "" {
			out = append(out, d.Title)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *Server) get(ctx context.Context, path string, out any) (err error) {
	ctx, span := tracing.Start(ctx, "plex.GET")
	defer func() {
		if err != nil {
			tracing.RecordError(span, err)
		}
		span.End()
	}()
	if s.BaseURL == "" {
		return errors.New("plex: no server address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(s.BaseURL, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Product", "clustarr")
	if s.Token != nil {
		t, err := s.Token(ctx)
		if err != nil {
			return fmt.Errorf("plex GET %s: %w", path, err)
		}
		req.Header.Set("X-Plex-Token", t)
	}
	hc := s.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("plex GET %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("plex GET %s: read: %w", path, err)
	}
	if len(body) > maxBody {
		return fmt.Errorf("plex GET %s: response too large", path)
	}
	if resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 256 {
			snippet = snippet[:256] + "…"
		}
		return fmt.Errorf("plex GET %s: %d: %s", path, resp.StatusCode, snippet)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("plex GET %s: decode: %w", path, err)
	}
	return nil
}
