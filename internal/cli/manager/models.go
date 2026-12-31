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
	"errors"
	"fmt"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"

	modelcontroller "github.com/mediactl/clustarr/app/inference/controller"
	"github.com/mediactl/clustarr/pkg/events"
)

// addModels registers the model controller (ADR-0035): each Model is kept
// as a StatefulSet of --model-image's engine, under --model-service, the
// chart's headless Service. Without --model-image nothing is registered,
// and a Model is left as it is declared.
func addModels(mgr ctrl.Manager, bus events.Bus, o Options) error {
	if o.ModelImage == "" {
		return nil
	}
	if o.ModelService == "" {
		return errors.New("manager: serving models needs the Service their pods answer under (--model-service)")
	}
	if o.Namespace == "" {
		return errors.New("manager: serving models needs the manager's own namespace (--namespace)")
	}
	r := &modelcontroller.Reconciler{
		Client:    mgr.GetClient(),
		Pods:      mgr.GetAPIReader(),
		Namespace: o.Namespace,
		Runtime:   modelcontroller.Runtime{Image: o.ModelImage, Service: o.ModelService, HubEndpoint: o.ModelHubEndpoint},
		Now:       time.Now,
	}
	if bus != nil {
		r.States, r.Holds = bus.KV(events.BucketModels), bus.KV(events.BucketProgress)
	}
	if err := r.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("manager: models: %w", err)
	}
	return nil
}
