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

package usenet

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download"
)

// A transfer leaves a primary that does not hold its post (owner,
// 2026-11-27: "frugal gets blacklisted when it's missing too many articles
// and then the download has to use easynews - reconciling the connections
// used"). On talos thirteen episodes that no primary held each asked its
// granted server for every article, then every other server for every
// article in turn, holding all eight slots and most of three providers'
// connections for an hour.
func TestATransferLeavesAPrimaryThatDoesNotHoldThePost(t *testing.T) {
	const parts = 600

	t.Run("the post is on the next primary: the first is left after a sample and its connections go back", func(t *testing.T) {
		// The next primary has no room yet, as easynews had none on talos:
		// the transfer used to go on asking the first for every article
		// under its grant while its chase waited.
		first, second, backup := newStubServer(t), newStubServer(t), newStubServer(t)
		payloads := make([][]byte, parts)
		for i := range payloads {
			payloads[i] = partPayload(byte(i+1), 64)
		}
		nzb := buildNZB(t, first, "Elsewhere", []fileSpec{{name: "episode.mkv", parts: payloads}})
		second.mirror(first)
		backup.mirror(first)
		refuseParts(upTo(parts), first)
		fp, sp, bp := first.provider("first", 4, 1), second.provider("second", 4, 2), backup.provider("bonus", 2, 3)
		bp.Backup = true
		ledger := newGateLedger(sp.Account())
		old := ledgerPollInterval
		ledgerPollInterval = 20 * time.Millisecond
		t.Cleanup(func() { ledgerPollInterval = old })
		c, _, _ := newTestClient(t, Config{
			Providers: []Provider{fp, sp, bp}, Ledger: ledger,
			// One transfer at a time, so its grant is all four connections:
			// one worker's chase waits for the second server while the
			// others fetch on, as on talos.
			MaxActive: 1, PipelineDepth: 4, HealthAction: downloadv1alpha1.HealthActionDelete,
		})
		id, err := c.Add(context.Background(), download.AddRequest{Name: "Elsewhere", Payload: nzb})
		require.NoError(t, err)

		left := func() bool {
			held, err := ledger.Held(context.Background(), fp.Account())
			return err == nil && held == 0 && first.askedTotal() >= lackSample
		}
		for deadline := time.Now().Add(5 * time.Second); !left() && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
		if !left() {
			held, _ := ledger.Held(context.Background(), fp.Account())
			it, _ := c.Get(context.Background(), id)
			require.FailNowf(t, "the transfer kept its grant on the server that refuses everything",
				"first: %d connections held, asked for %d articles; the job: %s %q", held, first.askedTotal(), it.Status, it.Message)
		}
		time.Sleep(10 * ledgerPollInterval) // nothing more is asked of the first while it waits for the second
		assert.Less(t, first.askedTotal(), parts/4, "the first was asked for %d of %d articles it does not hold", first.askedTotal(), parts)
		assert.Zero(t, second.askedTotal(), "the second was asked before it granted connections")

		ledger.open(sp.Account())
		it := waitForTerminal(t, c, id)
		require.Equal(t, download.StatusCompleted, it.Status, "message: %s", it.Message)
		assert.Equal(t, parts, second.servedTotal(), "the next primary serves every article once")
		assert.Zero(t, backup.askedTotal())
	})
	t.Run("the post is on no primary: it fails as missing after a sample of each", func(t *testing.T) {
		first, second, backup, c, nzb := backupShareRig(t, "Nowhere", parts)
		refuseParts(upTo(parts), first, second)
		id, err := c.Add(context.Background(), download.AddRequest{Name: "Nowhere", Payload: nzb})
		require.NoError(t, err)
		it := waitForTerminal(t, c, id)
		require.Equal(t, download.StatusFailed, it.Status, "message: %s", it.Message)
		assert.Equal(t, commonv1alpha1.DownloadFailureMissingArticles, it.FailureReason)
		// The verdict is the leave's ("no primary server holds the post")
		// or, when the first batch's failures were chased and judged before
		// the sample was in, the health floor's over the primaries.
		assert.Contains(t, it.Message, "primary server")
		assert.Less(t, first.askedTotal(), parts/4, "the first was asked for %d of %d", first.askedTotal(), parts)
		assert.Less(t, second.askedTotal(), parts/4, "the second was asked for %d of %d", second.askedTotal(), parts)
		assert.Less(t, backup.askedTotal(), backupSample, "the backup was asked for the post")
	})
	t.Run("a post whose head is missing everywhere is not given up", func(t *testing.T) {
		first, second, backup, c, nzb := backupShareRig(t, "Headless", parts)
		refuseParts(upTo(48), first, second)
		id, err := c.Add(context.Background(), download.AddRequest{Name: "Headless", Payload: nzb})
		require.NoError(t, err)
		it := waitForTerminal(t, c, id)
		require.Equal(t, download.StatusCompleted, it.Status, "message: %s", it.Message)
		assert.Equal(t, 48, backup.servedTotal(), "the backup fills the head")
		assert.Equal(t, parts-48, first.servedTotal()+second.servedTotal())
	})
	t.Run("a resumed post whose tail is on no server ends", func(t *testing.T) {
		// talos, 2026-12-30: two downloads resumed by the engine's restart
		// had fetched most of their post before its tail was taken down.
		// Each primary refused all it was asked and was left; with the last
		// left and more fetched than refused, the judgement was forgotten,
		// the refused articles waited for a next round, and that round left
		// every primary again. Neither ended in 18 hours: 135 connections
		// held at 0 B/s, every other download waiting for one.
		// A tail of thousands, on as many connections as talos gives a
		// transfer: after the judgement is forgotten, more than a sample's
		// worth of refused articles still waits for the next round.
		const parts, head = 6000, 4000
		first, second, third, backup := newStubServer(t), newStubServer(t), newStubServer(t), newStubServer(t)
		payloads := make([][]byte, parts)
		for i := range payloads {
			payloads[i] = partPayload(byte(i+1), 64)
		}
		// With par2 enough for the tail, as a release on talos has: the
		// health floor is what ends it, not a set that could never repair.
		recovery := make([][]byte, parts-head+parts/10)
		for i := range recovery {
			recovery[i] = partPayload(byte(i+7), 64)
		}
		nzb := buildNZB(t, first, "Tailless", []fileSpec{
			{name: "episode.mkv", parts: payloads},
			{name: "episode.par2", parts: [][]byte{partPayload(3, 64)}},
			{name: "episode.vol000+2600.par2", parts: recovery},
		})
		second.mirror(first)
		third.mirror(first)
		backup.mirror(first)
		tail := make([]int, 0, parts-head)
		for i := head; i < parts; i++ {
			tail = append(tail, i)
		}
		refuseParts(tail, first, second, third, backup)
		bp := backup.provider("bonus", 2, 4)
		bp.Backup = true
		root := t.TempDir()
		cfg := Config{
			// Three primaries, as talos has (frugal, newsdemon, easynews).
			Providers: []Provider{first.provider("first", 20, 1), second.provider("second", 20, 2), third.provider("third", 20, 3), bp},
			Ledger:    NewLocalLedger(), HealthAction: downloadv1alpha1.HealthActionDelete,
			ScratchDir: filepath.Join(root, "scratch"), DataDir: filepath.Join(root, "data"),
			ArticleRetryDelay: -1,
		}

		seed, err := New(cfg)
		require.NoError(t, err)
		parsed, err := parseNZB(nzb, defaultMaxNZBBytes)
		require.NoError(t, err)
		dir := filepath.Join(cfg.ScratchDir, "default", parsed.ID)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, nzbName), nzb, 0o644))
		j := seed.(*Client).newJob(parsed.ID, "Tailless", "default", dir, parsed)
		j.status = download.StatusDownloading
		// The head and the par2 are on disk from before the restart: all the
		// resumed transfer has left to ask for is the tail no server holds.
		for i := range head {
			j.done[0].set(i)
		}
		for fi := 1; fi < len(parsed.Files); fi++ {
			for si := range parsed.Files[fi].Segments {
				j.done[fi].set(si)
			}
		}
		require.NoError(t, j.checkpoint())
		require.NoError(t, seed.Close())

		resumed, err := New(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resumed.Close() })
		it := waitForTerminal(t, resumed, parsed.ID)
		require.Equal(t, download.StatusFailed, it.Status, "message: %s", it.Message)
		assert.Equal(t, commonv1alpha1.DownloadFailureMissingArticles, it.FailureReason)
		// Each server is asked for the tail about once more after its
		// sample (the retry, the chase), not round after round.
		for name, s := range map[string]*stubServer{"first": first, "second": second, "third": third, "backup": backup} {
			assert.LessOrEqual(t, s.askedTotal(), 2*(parts-head), "%s was asked for %d articles of a %d-article tail", name, s.askedTotal(), parts-head)
		}
	})
	t.Run("a primary that holds the post with holes is not left for them", func(t *testing.T) {
		// One article in twenty: far under the half that says the post is
		// not there. (The transfer may still move to the server its chase
		// recovers the holes from, moveGrant.)
		first, second, backup, c, nzb := backupShareRig(t, "Holes", parts)
		holes := make([]int, 0, parts/20)
		for i := 5; i < parts; i += 20 {
			holes = append(holes, i)
		}
		refuseParts(holes, first)
		id, err := c.Add(context.Background(), download.AddRequest{Name: "Holes", Payload: nzb})
		require.NoError(t, err)
		it := waitForTerminal(t, c, id)
		require.Equal(t, download.StatusCompleted, it.Status, "message: %s", it.Message)
		assert.Equal(t, parts, first.servedTotal()+second.servedTotal(), "each article is served once, by a primary")
		assert.Greater(t, first.servedTotal(), lackSample, "the first primary went on serving past the sample")
		assert.Zero(t, backup.askedTotal())
	})
}
