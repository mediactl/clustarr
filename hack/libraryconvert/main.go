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

	"github.com/mediactl/clustarr/pkg/library"
)

func main() {
	var (
		dsn      = flag.String("dsn", os.Getenv("CLUSTARR_LIBRARY_DSN"), "the library database, as its superuser")
		reverse  = flag.Bool("reverse", false, "put a native library back to the JSON storage (every live object at its version, with empty ownership records)")
		dump     = flag.String("dump", "library-native.jsonl", "-reverse: where the native objects are written before the schemas move")
		uiRole   = flag.String("ui-role", os.Getenv("CLUSTARR_LIBRARY_UI_ROLE"), "the ui's role, granted its share")
		readRole = flag.String("read-role", os.Getenv("CLUSTARR_LIBRARY_READ_ROLE"), "the read role, granted every table")
		contract = flag.String("contract-role", os.Getenv("CLUSTARR_LIBRARY_CONTRACT_ROLE"), "the role cluster-plex reads library_v1 as: its views, its limits")
	)
	flag.Parse()
	o := library.ConvertOptions{UIRole: *uiRole, ReadRole: *readRole, ContractRole: *contract}
	var (
		report *library.ConvertReport
		err    error
	)
	if *reverse {
		report, err = library.Reverse(context.Background(), *dsn, *dump, o)
	} else {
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
