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

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Ensure makes the files of a repository's tag present under dir and
// returns the path of the first. What the hub said the files are is kept
// beside them, so a start with the hub out of reach runs on what an
// earlier start downloaded: stale then says the hub was not asked. The
// hub's own refusals (no such repository, not authorised) are not that.
func (c *Client) Ensure(ctx context.Context, dir, repo, tag string, progress func(done, total int64)) (path string, stale bool, err error) {
	if !validRepo(repo) {
		return "", false, fmt.Errorf("%w: repository %q", ErrUnsafePath, repo)
	}
	record := filepath.Join(dir, filepath.FromSlash(repo), "."+tagOrLatest(tag)+".files.json")
	files, err := c.Resolve(ctx, repo, tag)
	switch {
	case err == nil:
	case errors.Is(err, ErrAuth), errors.Is(err, ErrNotFound), errors.Is(err, ErrNoGGUF), ctx.Err() != nil:
		return "", false, err
	default:
		first, held := kept(dir, repo, record)
		if !held {
			return "", false, err
		}
		return first, true, nil
	}
	path, err = c.Fetch(ctx, dir, repo, files, false, progress)
	if err != nil {
		return "", false, err
	}
	if raw, err := json.Marshal(files); err == nil {
		// Best effort: without it the next start asks the hub again,
		// which is what it does anyway.
		tmp := record + ".tmp"
		if os.WriteFile(tmp, raw, 0o644) == nil {
			_ = os.Rename(tmp, record)
		}
	}
	return path, false, nil
}

// kept is the first of the files an earlier Ensure recorded, when every one
// of them is there at its size.
func kept(dir, repo, record string) (string, bool) {
	raw, err := os.ReadFile(record)
	if err != nil {
		return "", false
	}
	var files []File
	if json.Unmarshal(raw, &files) != nil || len(files) == 0 {
		return "", false
	}
	var first string
	for i, f := range files {
		if !validPath(f.Path) {
			return "", false
		}
		p := filepath.Join(dir, filepath.FromSlash(repo), filepath.FromSlash(f.Path))
		st, err := os.Stat(p)
		if err != nil || st.Size() != f.Size {
			return "", false
		}
		if i == 0 {
			first = p
		}
	}
	return first, true
}
