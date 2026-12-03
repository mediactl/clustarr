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

package uicli

import (
	"context"
	"os"

	"github.com/mediactl/clustarr/internal/cli"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// buildData is the ui's connection to the manager's data service (ADR-0028)
// at address, with the token of $CLUSTARR_DATA_TOKEN: everything the ui
// reads and every change it asks for. Nil, and a close that does nothing,
// for no address: the pages are then empty and every action is refused. It
// does not connect: the first call does, and a call made while the manager
// is away fails and may be made again.
func buildData(ctx context.Context, address string) (*dataclient.Client, func()) {
	logger := logging.FromContext(ctx)
	if address == "" {
		logger.Info("no data service address (--data-address, $" + cli.EnvDataAddress + "); ui will serve empty pages and refuse every action")
		return nil, func() {}
	}
	c, err := dataclient.Dial(address, dataclient.Options{Token: os.Getenv(cli.EnvDataToken), Origin: "ui"})
	if err != nil {
		logger.Error("the data service's address; ui will serve empty pages and refuse every action", "address", address, "err", err)
		return nil, func() {}
	}
	return c, func() { _ = c.Close() }
}
