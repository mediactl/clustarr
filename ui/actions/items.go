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

package actions

import (
	"context"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// What a page asks of an item whatever its kind is asked of the data
// service (clustarr.v1.ItemService, ADR-0028), which writes the setting or
// the annotation the item's controllers act on. An action here names the
// item by the kind its route names ("movie", "series", "episode", ...) and
// its id; the service refuses a kind that is none, an item that is not
// there, and what only an item's parent is asked.

// SetMonitored sets whether an item is monitored. A series switched from
// unmonitored to monitored has every season but its specials monitored
// with it (owner, 2026-10-27), which is the service's to do.
func (a *Actions) SetMonitored(ctx context.Context, kind, name string, monitored bool) error {
	_, err := ask(ctx, a, "SetMonitored", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.SetItemMonitoredResponse, error) {
		return c.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: MediaKind(kind), Id: name, Monitored: monitored})
	})
	return err
}

// RefreshMetadata asks for an item's metadata to be fetched again (design
// 2026-09-23-library-page-design, "Metadata refresh"). An episode and an
// issue have none of their own and are refused.
func (a *Actions) RefreshMetadata(ctx context.Context, kind, name string) error {
	_, err := ask(ctx, a, "RefreshMetadata", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.RefreshItemMetadataResponse, error) {
		return c.RefreshItemMetadata(ctx, &pb.RefreshItemMetadataRequest{Kind: MediaKind(kind), Id: name})
	})
	return err
}

// RequestDelete asks for an item's removal from the library (docs/
// superpowers/specs/2026-09-30-library-delete-design.md): with its files
// when files, and kept from import lists when exclude. The library-delete
// controller carries it out; an episode and an issue go with their parent
// and are refused.
func (a *Actions) RequestDelete(ctx context.Context, kind, name string, files, exclude bool) error {
	_, err := ask(ctx, a, "RequestDelete", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.DeleteItemResponse, error) {
		return c.DeleteItem(ctx, &pb.DeleteItemRequest{Kind: MediaKind(kind), Id: name, DeleteFiles: files, AddExclusion: exclude})
	})
	return err
}

// CancelDelete withdraws a removal that is pending or was refused.
func (a *Actions) CancelDelete(ctx context.Context, kind, name string) error {
	_, err := ask(ctx, a, "CancelDelete", itemService, func(ctx context.Context, c pb.ItemServiceClient) (*pb.CancelItemDeleteResponse, error) {
		return c.CancelItemDelete(ctx, &pb.CancelItemDeleteRequest{Kind: MediaKind(kind), Id: name})
	})
	return err
}

// SetSeasonMonitored sets whether one season of a series is monitored, the
// other seasons as they are, and answers the season as it then stands. The
// service writes the series' list of seasons at the version it read it at,
// again when another writer got in between.
func (a *Actions) SetSeasonMonitored(ctx context.Context, series string, number int32, monitored bool) (*pb.Season, error) {
	return ask(ctx, a, "SetSeasonMonitored", seriesService, func(ctx context.Context, c pb.SeriesServiceClient) (*pb.Season, error) {
		return c.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Series: series, Number: number, Monitored: monitored}})
	})
}
