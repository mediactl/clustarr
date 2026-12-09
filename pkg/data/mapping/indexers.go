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

package mapping

import (
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var _ = enum[commonv1.Protocol, pb.Protocol](commonv1.ProtocolTorrent, commonv1.ProtocolUsenet, commonv1.ProtocolDirect)

// Indexer, IndexerDefinition and IndexerProxy.
var (
	_ = enum[indexv1.LimitUnit, pb.LimitUnit](indexv1.LimitUnitDay, indexv1.LimitUnitHour)
	_ = enum[indexv1.DefinitionType, pb.DefinitionType](
		indexv1.DefinitionTypePublic, indexv1.DefinitionTypeSemiPrivate, indexv1.DefinitionTypePrivate)
	_ = enum[indexv1.IndexerProxyType, pb.IndexerProxyType](
		indexv1.IndexerProxyTypeFlareSolverr, indexv1.IndexerProxyTypeHTTP, indexv1.IndexerProxyTypeSocks4, indexv1.IndexerProxyTypeSocks5)

	Indexers           = Kind[indexv1.Indexer, *indexv1.Indexer, *pb.Indexer]{GVK: indexv1.GroupVersion.WithKind("Indexer")}
	IndexerDefinitions = Kind[indexv1.IndexerDefinition, *indexv1.IndexerDefinition, *pb.IndexerDefinition]{
		GVK: indexv1.GroupVersion.WithKind("IndexerDefinition"),
	}
	IndexerProxies = Kind[indexv1.IndexerProxy, *indexv1.IndexerProxy, *pb.IndexerProxy]{
		GVK: indexv1.GroupVersion.WithKind("IndexerProxy"),
	}
)

// DownloadClient.
var (
	_ = enum[downloadv1.HealthAction, pb.HealthAction](downloadv1.HealthActionPause, downloadv1.HealthActionDelete)
	_ = enum[downloadv1.QuotaPeriod, pb.QuotaPeriod](downloadv1.QuotaPeriodMonth, downloadv1.QuotaPeriodNever)

	// A pod's resource claims are no setting of an engine; resyncSeq is the
	// engines' own counter.
	DownloadClients = Kind[downloadv1.DownloadClient, *downloadv1.DownloadClient, *pb.DownloadClient]{
		GVK: downloadv1.GroupVersion.WithKind("DownloadClient"), Unexposed: []string{"spec.resources.claims", "status.resyncSeq"},
	}
)
