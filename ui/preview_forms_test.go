//go:build preview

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

package ui_test

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
)

// TestPreviewSettingsForms is not a test but a preview rig for the Settings
// forms: it serves the ui over an in-process data service and a fake
// client -- no cluster, no bus -- holding one download client of each
// protocol and a tracker and a Library Genesis indexer, on $PREVIEW_ADDR
// (default 127.0.0.1:8098) until $PREVIEW_STOP exists. A form's fields that
// follow another field are shown and hidden by the page's script, which
// only a browser runs (CLAUDE.md: a markup change is checked in one):
//
//	PREVIEW_STOP=/tmp/preview.stop go test -tags preview -count=1 -v \
//	    -timeout 4h -run TestPreviewSettingsForms ./ui/
//
// then open http://127.0.0.1:8098/settings/indexers once it prints
// FORMS READY. Every write lands in the fake client and is gone with it.
func TestPreviewSettingsForms(t *testing.T) {
	stop := os.Getenv("PREVIEW_STOP")
	if stop == "" {
		t.Skip("PREVIEW_STOP is unset: this is a preview rig, not a test")
	}
	addr := os.Getenv("PREVIEW_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8098"
	}
	client := func(name string, spec downloadv1.DownloadClientSpec) *downloadv1.DownloadClient {
		return &downloadv1.DownloadClient{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"}, Spec: spec}
	}
	srv, _ := settingsServer(t,
		client("torrents", downloadv1.DownloadClientSpec{Protocol: commonv1alpha1.ProtocolTorrent, Torrent: &downloadv1.TorrentSpec{}}),
		client("usenet", downloadv1.DownloadClientSpec{Protocol: commonv1alpha1.ProtocolUsenet, Usenet: &downloadv1.UsenetSpec{}}),
		client("http", downloadv1.DownloadClientSpec{Protocol: commonv1alpha1.ProtocolDirect, Direct: &downloadv1.DirectSpec{}}),
		&indexv1.Indexer{
			ObjectMeta: metav1.ObjectMeta{Name: "newznab", Namespace: "media"},
			Spec: indexv1.IndexerSpec{
				BaseURL: "https://indexer.example", Priority: 25,
				Generic: &indexv1.GenericNewznab{Protocol: commonv1alpha1.ProtocolUsenet, APIPath: "/api"},
			},
		},
		&indexv1.Indexer{
			ObjectMeta: metav1.ObjectMeta{Name: "libgen", Namespace: "media"},
			Spec: indexv1.IndexerSpec{
				BaseURL: "https://libgen.li", Priority: 25, DownloadClientRef: new("http"),
				Libgen: &indexv1.LibgenSpec{Mirrors: []string{"https://libgen.bz", "https://libgen.la"}},
			},
		},
	)
	ln, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = hs.Serve(ln) }()
	defer func() { _ = hs.Close() }()

	fmt.Println("FORMS READY", "http://"+ln.Addr().String()+"/settings/indexers")
	for {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
