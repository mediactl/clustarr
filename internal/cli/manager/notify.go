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
	"strings"

	"golang.org/x/time/rate"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/mediactl/clustarr/app/notify"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// DefaultNotifySecretKey is the key of the webhook's address in
// --notify-secret.
const DefaultNotifySecretKey = "url"

// notifyRate paces the webhook: a burst of failed transcodes after an
// outage is a few messages a second at most, and a receiver that rate limits
// answers 429 and is retried.
const (
	notifyRate  rate.Limit = 5
	notifyBurst            = 10
)

// notifyURL reads the webhook's address from --notify-secret at each post,
// uncached, so a rotated Secret is the next post's. An error names the
// Secret and never its contents.
func notifyURL(mgr ctrl.Manager, o Options) func(context.Context) (string, error) {
	secrets := mgr.GetAPIReader()
	key := types.NamespacedName{Namespace: o.Namespace, Name: o.NotifySecret}
	return func(ctx context.Context) (string, error) {
		var s corev1.Secret
		if err := secrets.Get(ctx, key, &s); err != nil {
			return "", fmt.Errorf("the notification Secret %s: %w", key, err)
		}
		u := strings.TrimSpace(string(s.Data[o.NotifySecretKey]))
		if u == "" {
			return "", fmt.Errorf("the notification Secret %s has no %q", key, o.NotifySecretKey)
		}
		return u, nil
	}
}

// addNotifier registers the leader-only notifier (app/notify): library events
// that match a --notify-rule, posted to the address in --notify-secret.
// Without a Secret named, or without a rule, nothing is registered and no
// durable consumer reads the events.
func addNotifier(mgr ctrl.Manager, bus events.Subscriber, o Options) error {
	if o.NotifySecret == "" || len(o.NotifyRules) == 0 {
		return nil
	}
	rules, err := notify.ParseRules(o.NotifyRules)
	if err != nil {
		return err
	}
	n := &notify.Notifier{
		Rules:   rules,
		URL:     notifyURL(mgr, o),
		Limiter: rate.NewLimiter(notifyRate, notifyBurst),
	}
	if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error { return n.Start(ctx, bus) })); err != nil {
		return fmt.Errorf("manager: add the notifier: %w", err)
	}
	return nil
}
