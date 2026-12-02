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
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// Data is the manager's data service as the actions call it (ADR-0028):
// the typed clients of clustarr.v1. An action that is moved onto it holds
// no Kubernetes client and names no custom resource: it asks the service,
// which writes what the manager's controllers act on. The owner's ruling
// (2026-12-02): the ui "only uses the grpc client and never k8s
// clients/crds"; the actions move here one family at a time, and
// test/guards holds the list of the files still to move.
type Data struct {
	Downloads pb.DownloadServiceClient
}

// DataOf is the Data of a connection to the data service; the zero Data
// for none.
func DataOf(c *dataclient.Client) Data {
	if c == nil {
		return Data{}
	}
	return Data{Downloads: c.Downloads}
}

// WithData gives the actions their data service. It returns a, or a new
// Actions when a is nil: an action on the data service needs no cluster
// writer.
func (a *Actions) WithData(d Data) *Actions {
	if a == nil {
		a = &Actions{}
	}
	a.data = d
	return a
}

// What the data service refused, as a handler tells them apart.
var (
	// ErrNotFound: what the action names is not there.
	ErrNotFound = errors.New("actions: not found")
	// ErrConflict: it is there already, or it changed since it was read.
	ErrConflict = errors.New("actions: conflict")
	// ErrForbidden: the service does not let this caller do it.
	ErrForbidden = errors.New("actions: forbidden")
)

// dataErr is a call's error as the actions' own: the service's code as one
// of the sentinels a handler maps to its answer, with the service's
// message.
func dataErr(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	switch st.Code() {
	case codes.InvalidArgument, codes.OutOfRange:
		return fmt.Errorf("%w: %s", ErrInvalid, st.Message())
	case codes.NotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, st.Message())
	case codes.AlreadyExists, codes.Aborted:
		return fmt.Errorf("%w: %s", ErrConflict, st.Message())
	case codes.PermissionDenied, codes.Unauthenticated:
		return fmt.Errorf("%w: %s", ErrForbidden, st.Message())
	case codes.Unavailable:
		return fmt.Errorf("%w: the data service is away: %s", ErrNoWriter, st.Message())
	}
	return fmt.Errorf("actions: %s", st.Message())
}

// MediaKind is the kind a route names ("movie", "series", "episode", ...)
// as the data service names it; the unspecified kind for a name that is
// none, which the service refuses.
func MediaKind(kind string) pb.MediaKind {
	return pb.MediaKind(pb.MediaKind_value["MEDIA_KIND_"+strings.ToUpper(kind)])
}
