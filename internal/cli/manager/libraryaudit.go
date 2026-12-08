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

package manager

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/mediactl/clustarr/internal/cli/librarycli"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// newLibraryCommand is `manager library`: one-off requests to the library
// store, run in a manager pod with kubectl exec, where the pod's
// environment carries the store's address. A request is a row the leader
// reads, never a flag: a flag would need a roll.
func newLibraryCommand() *cobra.Command {
	lib := &cobra.Command{
		Use:   "library",
		Short: "Requests to the library store, made from a manager pod",
		Args:  cobra.NoArgs,
	}
	var dsn string
	audit := &cobra.Command{
		Use:   "audit",
		Short: "Ask the leader's pacer to pass every key once, now (the on-demand audit)",
		Long: "audit writes an on-demand audit request (the ADR-0025 batch, C9). The leader's\n" +
			"pacer reads it within a minute and passes every key once, in key order, at the\n" +
			"fan-out's live rate (25 a second), ahead of its version and audit lanes. A pass that\n" +
			"writes on a key that was not due is that start's miss:\n" +
			"clustarr_audit_ondemand_misses_total{kind,planner}. clustarr_audit_ondemand_remaining\n" +
			"falls to 0 when every key has passed. A request made while one runs restarts it.\n\n" +
			"Run it after every deliberate start: kubectl exec <manager pod> -- manager library audit",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return requestAudit(cmd.Context(), cmd.OutOrStdout(), k8s.Options{LibraryDSN: dsn})
		},
	}
	audit.Flags().StringVar(&dsn, "library-dsn", "",
		"The library store's Postgres address; empty reads $"+library.EnvDSN+", as the pod's environment sets it.")
	lib.AddCommand(audit)
	return lib
}

// requestAudit writes the on-demand audit request and says when it was
// made.
func requestAudit(ctx context.Context, out io.Writer, o k8s.Options) error {
	store, err := librarycli.Open(ctx, o, library.Options{Name: "clustarr-libraryaudit"})
	if err != nil {
		return fmt.Errorf("library audit: %w", err)
	}
	defer func() { _ = store.Close() }()
	p := &readwrite.Progress{DB: store.DB(), Now: time.Now}
	if err := p.RequestAudit(ctx); err != nil {
		return fmt.Errorf("library audit: %w", err)
	}
	at, _, err := p.AuditRequested(ctx)
	if err != nil {
		return fmt.Errorf("library audit: %w", err)
	}
	_, err = fmt.Fprintf(out, "on-demand audit requested at %s: the leader's pacer starts it within a minute.\n"+
		"Watch clustarr_audit_ondemand_remaining fall to 0; the start's misses are clustarr_audit_ondemand_misses_total.\n",
		at.UTC().Format(time.RFC3339))
	return err
}
