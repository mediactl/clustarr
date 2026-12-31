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

// Command recommend-ratings turns a public ratings archive into the compact
// object the recommendation engine trains from (ADR-0034, design section
// 6.1), for a cluster with no way out. It writes a file and, with -put, puts
// it into the object store the recommend agent trains from.
//
//	recommend-ratings -archive ml-32m.zip -out movielens-32m.ratings
//	recommend-ratings -fetch /var/tmp/ratings -out movielens-32m.ratings
//	recommend-ratings -archive ml-32m.zip -out movielens-32m.ratings -put
//
// -put connects as the agent does: -nats-url (NATS_URL) and the CLUSTARR_S3_*
// environment of the cluster's Deployments, reachable from where this runs.
//
// The archive's SHA-256 is checked against the dataset's, then the object
// is read back whole. The dataset's terms bind whoever runs this and holds
// the output, which is a transformation of it.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
)

type options struct {
	dataset, archive, fetch, out string
	skipHash, put                bool
	natsURL                      string
}

func main() {
	var o options
	flag.StringVar(&o.dataset, "dataset", ratings.MovieLens32MName, "the dataset's name")
	flag.StringVar(&o.archive, "archive", "", "a local copy of the dataset's archive")
	flag.StringVar(&o.fetch, "fetch", "", "download the archive into this directory instead of -archive")
	flag.StringVar(&o.out, "out", "", "where the compact object is written")
	flag.BoolVar(&o.skipHash, "skip-hash", false,
		"do not check -archive's SHA-256; only for a copy you zipped again yourself, whose digest cannot match")
	flag.BoolVar(&o.put, "put", false,
		"put the compact object into the object store; needs the CLUSTARR_S3_* of the cluster's Deployments")
	flag.StringVar(&o.natsURL, "nats-url", os.Getenv(cli.EnvNATSURL), "NATS, for -put")
	flag.Parse()
	if o.out == "" || (o.archive == "") == (o.fetch == "") || (o.skipHash && o.archive == "") {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, o)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "recommend-ratings:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options) error {
	ds, ok := ratings.Lookup(o.dataset)
	if !ok {
		return fmt.Errorf("unknown dataset %q", o.dataset)
	}
	fmt.Printf("%s\nterms: %s\ncite: %s\n\n", ds.Name, ds.License, ds.Acknowledgement)

	start := time.Now()
	archive := o.archive
	switch {
	case o.fetch != "":
		var err error
		if archive, err = (ratings.Fetcher{}).Fetch(ctx, ds, o.fetch); err != nil {
			return err
		}
		fmt.Printf("fetched and verified %s in %s\n", archive, since(start))
	case o.skipHash:
		fmt.Println("SHA-256 NOT checked")
	default:
		if err := ratings.Verify(ctx, ds, archive); err != nil {
			return err
		}
		fmt.Printf("SHA-256 matches, checked in %s\n", since(start))
	}

	start = time.Now()
	sum, err := write(ctx, ds, archive, o.out)
	if err != nil {
		return err
	}
	fmt.Printf("compacted in %s\n", since(start))
	fmt.Printf("  people     %d\n  ratings    %d kept\n  dropped    %d with no TMDB id, %d duplicates of one TMDB id\n",
		sum.People, sum.Ratings, sum.NoTMDB, sum.Duplicates)
	fmt.Printf("  last day   %s\n  size       %d bytes (%.1f MB), %.2f a rating\n",
		sum.Last().Format(time.DateOnly), sum.Size(), float64(sum.Size())/1e6,
		float64(sum.Size())/float64(max(sum.Ratings, 1)))
	if err := readBack(o.out); err != nil || !o.put {
		return err
	}
	return connectAndPut(ctx, o.natsURL, ds, sum, !o.skipHash, o.out)
}

// write compacts the archive beside out and renames it into place.
func write(ctx context.Context, ds ratings.Dataset, archive, out string) (sum ratings.Summary, err error) {
	dir := filepath.Dir(out)
	f, err := os.CreateTemp(dir, filepath.Base(out)+".*.partial")
	if err != nil {
		return sum, err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	w := bufio.NewWriterSize(f, 1<<20)
	if sum, err = ratings.Compact(ctx, ds, archive, w, ratings.CompactOptions{ScratchDir: dir}); err != nil {
		return sum, err
	}
	if err = w.Flush(); err != nil {
		return sum, err
	}
	if err = f.Close(); err != nil {
		return sum, err
	}
	return sum, os.Rename(f.Name(), out)
}

// readBack streams the object as a trainer would and says how fast.
func readBack(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	start := time.Now()
	r, err := ratings.NewReader(f, 0)
	if err != nil {
		return err
	}
	var people, n int64
	if err := r.Each(func(_ int64, list []ratings.Rating) error {
		people++
		n += int64(len(list))
		return nil
	}); err != nil {
		return err
	}
	took := time.Since(start).Seconds()
	fmt.Printf("read back %d people, %d ratings in %.2fs: %.0f people/s, %.1f million ratings/s\n",
		people, n, took, float64(people)/took, float64(n)/took/1e6)
	return nil
}

func since(t time.Time) time.Duration { return time.Since(t).Round(time.Millisecond) }
