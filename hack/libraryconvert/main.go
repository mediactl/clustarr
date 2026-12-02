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

// Command libraryconvert moves clustarr's library store from the JSON
// storage to the native one in place, or back (the native-columns design,
// sections 5.3 to 5.6b; docs/runbooks/library-native-columns-cutover.md).
// It runs as a Job, connected as the database's superuser, with the fence
// up: nothing else connected. It prints its report as JSON and exits non-
// zero on any problem its checks find, before anything starts.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"k8s.io/apimachinery/pkg/runtime"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
)

func main() {
	var (
		dsn      = flag.String("dsn", os.Getenv("CLUSTARR_LIBRARY_DSN"), "the library database, as its superuser")
		owner    = flag.String("owner", os.Getenv("CLUSTARR_LIBRARY_OWNER_ROLE"), "the manager's role: the new schema and everything in it are its")
		reverse  = flag.Bool("reverse", false, "put a native library back to the JSON storage (every live object at its version, with empty ownership records)")
		abort    = flag.Bool("abort", false, "undo a conversion before the manager's first start (completed or failed): the JSON library back, the manager's memory kept")
		unfence  = flag.Bool("unfence", false, "open the database again to PUBLIC and the library's roles (the runbook's start step)")
		dump     = flag.String("dump", "library-native", "-reverse: the file prefix each kind's native objects are written to before the schemas move")
		uiRole   = flag.String("ui-role", os.Getenv("CLUSTARR_LIBRARY_UI_ROLE"), "the ui's role, granted its share")
		readRole = flag.String("read-role", os.Getenv("CLUSTARR_LIBRARY_READ_ROLE"), "the read role, granted every table")
		contract = flag.String("contract-role", os.Getenv("CLUSTARR_LIBRARY_CONTRACT_ROLE"), "the role cluster-plex reads library_v1 as: its views, its limits")
	)
	flag.Parse()
	scheme := runtime.NewScheme()
	if err := catalogv1alpha1.AddToScheme(scheme); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	o := library.ConvertOptions{Owner: *owner, UIRole: *uiRole, ReadRole: *readRole, ContractRole: *contract, Scheme: scheme}
	var (
		report *library.ConvertReport
		err    error
	)
	switch {
	case *unfence:
		err = library.Unfence(context.Background(), *dsn, o)
	case *abort:
		err = library.Abort(context.Background(), *dsn, o)
	case *reverse:
		report, err = library.Reverse(context.Background(), *dsn, *dump, o)
	default:
		report, err = library.Convert(context.Background(), *dsn, o)
	}
	if report != nil {
		out, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(out))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
