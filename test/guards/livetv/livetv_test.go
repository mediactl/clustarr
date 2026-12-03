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

// Package livetv_test holds both installers' Live TV objects to the manager
// they serve (Live TV spec 2026-10-07 §5.0, §5.3): the one livetv Service,
// the tuner's port and flags, and the NetworkPolicy that guards the tuner
// port alone.
package livetv_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/mediactl/clustarr/internal/cli/manager"
)

// rendered is one installer's objects this test reads.
type rendered struct {
	name        string
	deployments []appsv1.Deployment
	services    []corev1.Service
	policies    []networkingv1.NetworkPolicy
	roles       []rbacv1.Role
	bindings    []rbacv1.RoleBinding
}

// executor is the Live TV executor's Deployment and its one container.
func (r rendered) executor(t *testing.T) (*appsv1.Deployment, *corev1.Container) {
	t.Helper()
	for i := range r.deployments {
		if r.deployments[i].Spec.Template.Labels["app.kubernetes.io/component"] == "livetv" {
			return &r.deployments[i], &r.deployments[i].Spec.Template.Spec.Containers[0]
		}
	}
	t.Fatalf("%s renders no livetv Deployment", r.name)
	return nil, nil
}

func (r rendered) manager(t *testing.T) (*appsv1.Deployment, *corev1.Container) {
	t.Helper()
	for i := range r.deployments {
		if r.deployments[i].Spec.Template.Labels["app.kubernetes.io/component"] == "manager" {
			return &r.deployments[i], &r.deployments[i].Spec.Template.Spec.Containers[0]
		}
	}
	t.Fatalf("%s renders no manager Deployment", r.name)
	return nil, nil
}

func (r rendered) livetvService(t *testing.T) *corev1.Service {
	t.Helper()
	for i := range r.services {
		if strings.HasSuffix(r.services[i].Name, "livetv") {
			return &r.services[i]
		}
	}
	t.Fatalf("%s renders no livetv Service", r.name)
	return nil
}

// installers renders the chart with args, and kustomize's deployable form.
func installers(t *testing.T, helmArgs ...string) []rendered {
	t.Helper()
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)
	helm, kustomize := tool(t, "helm"), tool(t, "kustomize")
	return []rendered{
		decode(t, "helm", run(t, root, helm, append([]string{"template", "clustarr", "charts/clustarr", "--namespace", "clustarr-system"}, helmArgs...)...)),
		decode(t, "kustomize", run(t, root, kustomize, "build", "config/default")),
	}
}

func tool(t *testing.T, name string) string {
	t.Helper()
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if out, err := exec.Command("go", "env", "GOPATH").Output(); err == nil {
		p := filepath.Join(strings.TrimSpace(string(out)), "bin", name)
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	t.Skipf("%s is not installed (PATH or $(go env GOPATH)/bin)", name)
	return ""
}

func run(t *testing.T, dir, bin string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Run(), "%s %s\n%s", bin, strings.Join(args, " "), stderr.String())
	return stdout.Bytes()
}

func decode(t *testing.T, name string, in []byte) rendered {
	t.Helper()
	r := rendered{name: name}
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(in), 4096)
	for {
		var obj map[string]any
		if err := dec.Decode(&obj); errors.Is(err, io.EOF) {
			return r
		} else if err != nil {
			t.Fatalf("decode %s's render: %v", name, err)
		}
		into := func(v any) { require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj, v)) }
		switch obj["kind"] {
		case "Deployment":
			var d appsv1.Deployment
			into(&d)
			r.deployments = append(r.deployments, d)
		case "Service":
			var s corev1.Service
			into(&s)
			r.services = append(r.services, s)
		case "NetworkPolicy":
			var p networkingv1.NetworkPolicy
			into(&p)
			r.policies = append(r.policies, p)
		case "Role":
			var role rbacv1.Role
			into(&role)
			r.roles = append(r.roles, role)
		case "RoleBinding":
			var b rbacv1.RoleBinding
			into(&b)
			r.bindings = append(r.bindings, b)
		}
	}
}

// arg is the value of --name in args.
func arg(args []string, name string) (string, bool) {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--"+name+"="); ok {
			return v, true
		}
	}
	return "", false
}

func subset(sub, of map[string]string) bool {
	for k, v := range sub {
		if of[k] != v {
			return false
		}
	}
	return len(sub) > 0
}

func portNamed(c *corev1.Container, name string) (corev1.ContainerPort, bool) {
	for _, p := range c.Ports {
		if p.Name == name {
			return p, true
		}
	}
	return corev1.ContainerPort{}, false
}

// TestLiveTVServiceSelectsTheExecutorInBothInstallers (ADR-0025 part 8): the
// tuner runs in the Live TV executor, so the one livetv Service -- every
// IPTVProvider's status.address -- selects the executor's pod, on the port
// the executor binds; the manager declares no tuner port and still names the
// Service, whose EndpointSlices tell it whether the executor is reachable.
// The executor is one replica replaced by Recreate, since one process holds
// a provider's upstream connections.
func TestLiveTVServiceSelectsTheExecutorInBothInstallers(t *testing.T) {
	for _, r := range installers(t) {
		t.Run(r.name, func(t *testing.T) {
			_, mgr := r.manager(t)
			dep, ctr := r.executor(t)
			svc := r.livetvService(t)
			require.True(t, subset(svc.Spec.Selector, dep.Spec.Template.Labels), "the livetv Service selects the executor's pod: %v", svc.Spec.Selector)
			mdep, _ := r.manager(t)
			assert.False(t, subset(svc.Spec.Selector, mdep.Spec.Template.Labels), "and never the manager's")
			var http *corev1.ServicePort
			for i := range svc.Spec.Ports {
				if svc.Spec.Ports[i].Name == "http" {
					http = &svc.Spec.Ports[i]
				}
			}
			require.NotNil(t, http)
			assert.Equal(t, int32(80), http.Port, "status.address is the Service on port 80")
			assert.Equal(t, "livetv", http.TargetPort.String())

			port, ok := portNamed(ctr, "livetv")
			require.True(t, ok, "the executor's container declares a livetv port")
			bind, ok := arg(ctr.Args, "livetv-bind-address")
			require.True(t, ok, "--livetv-bind-address")
			_, p, err := net.SplitHostPort(bind)
			require.NoError(t, err)
			assert.Equal(t, p, strconv.Itoa(int(port.ContainerPort)), "the tuner listens on the port the Service targets")
			_, ok = portNamed(mgr, "livetv")
			assert.False(t, ok, "the manager holds no tuner")
			name, _ := arg(mgr.Args, "livetv-service")
			assert.Equal(t, svc.Name, name, "--livetv-service names the Service")

			require.NotNil(t, dep.Spec.Replicas)
			assert.Equal(t, int32(1), *dep.Spec.Replicas, "one process holds a provider's upstream connections")
			assert.Equal(t, appsv1.RecreateDeploymentStrategyType, dep.Spec.Strategy.Type, "never two executors at once")
		})
	}
}

// TestTheExecutorReadsSecretsAndNothingElse (ADR-0025 part 8): the Live TV
// executor's ServiceAccount is bound to one Role in its namespace, and the
// Role's one rule is get on Secrets -- no list, no watch, no custom
// resource, nothing written. Both installers.
func TestTheExecutorReadsSecretsAndNothingElse(t *testing.T) {
	for _, r := range installers(t) {
		t.Run(r.name, func(t *testing.T) {
			dep, _ := r.executor(t)
			sa := dep.Spec.Template.Spec.ServiceAccountName
			require.NotEmpty(t, sa)
			var bound []string
			for _, b := range r.bindings {
				for _, s := range b.Subjects {
					if s.Kind == "ServiceAccount" && s.Name == sa {
						require.Equal(t, "Role", b.RoleRef.Kind, "a Role in its namespace, not a ClusterRole")
						bound = append(bound, b.RoleRef.Name)
					}
				}
			}
			require.Len(t, bound, 1, "the executor's ServiceAccount is bound once")
			var role *rbacv1.Role
			for i := range r.roles {
				if r.roles[i].Name == bound[0] {
					role = &r.roles[i]
				}
			}
			require.NotNil(t, role, "the bound Role is rendered")
			assert.Equal(t, []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}}, role.Rules)
		})
	}
}

// TestTheExecutorRollsOnlyWithItsOwnImage (ADR-0025 part 8): a roll of the
// executor cuts every stream being watched, so it must not roll with every
// chart version or with the manager's image. Its pod template carries no
// helm.sh/chart label, and its image is image.livetv: a tag a deploy must
// name once it names the manager's.
func TestTheExecutorRollsOnlyWithItsOwnImage(t *testing.T) {
	plain := installers(t)[0]
	dep, ctr := plain.executor(t)
	assert.NotContains(t, dep.Spec.Template.Labels, "helm.sh/chart", "a chart version in the pod template rolls the executor with every chart")

	moved := installers(t, "--set", "image.clustarr.tag=sha-manager", "--set", "image.livetv.tag=sha-livetv")[0]
	mdep, mctr := moved.executor(t)
	assert.True(t, strings.HasSuffix(mctr.Image, ":sha-livetv"), "the executor runs image.livetv's tag: %s", mctr.Image)
	assert.Equal(t, "sha-livetv", mdep.Spec.Template.Labels["app.kubernetes.io/version"])
	_, mgr := moved.manager(t)
	assert.True(t, strings.HasSuffix(mgr.Image, ":sha-manager"))

	// A deploy that names the manager's build and not the executor's is
	// refused: the executor never follows the manager's image unasked.
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), tool(t, "helm"), "template", "clustarr", "charts/clustarr", "--namespace", "clustarr-system", "--set", "image.clustarr.tag=sha-manager")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "the chart rendered an executor that follows the manager's image")
	assert.Contains(t, string(out), "image.livetv.tag is required")
	// With Live TV off there is no executor to name a build for.
	_ = run(t, root, tool(t, "helm"), "template", "clustarr", "charts/clustarr", "--set", "image.clustarr.tag=sha-manager", "--set", "livetv.enabled=false")

	// Moving the manager's image alone changes nothing of the executor's pod
	// template once its own tag is set.
	other := installers(t, "--set", "image.clustarr.tag=sha-manager-2", "--set", "image.livetv.tag=sha-livetv")[0]
	odep, _ := other.executor(t)
	assert.Equal(t, mdep.Spec.Template, odep.Spec.Template, "the manager's image moved the executor's pod template")
	_ = ctr
}

// TestLiveTVPolicyGuardsTheExecutorsTunerPort (Live TV spec §5.3): the tuner
// has no authentication, so its port admits Plex's pods alone; the policy
// selects the executor's pod, and a policy that selects a pod denies every
// port it does not list, so the executor's other ports are listed open.
func TestLiveTVPolicyGuardsTheExecutorsTunerPort(t *testing.T) {
	for _, r := range installers(t, "--set", "autoscaling.enabled=true") {
		t.Run(r.name, func(t *testing.T) {
			dep, ctr := r.executor(t)
			mdep, _ := r.manager(t)
			var pol *networkingv1.NetworkPolicy
			for i := range r.policies {
				assert.False(t, subset(r.policies[i].Spec.PodSelector.MatchLabels, mdep.Spec.Template.Labels), "no policy selects the manager: it holds no tuner")
				if subset(r.policies[i].Spec.PodSelector.MatchLabels, dep.Spec.Template.Labels) {
					require.Nil(t, pol, "one policy selects the executor")
					pol = &r.policies[i]
				}
			}
			require.NotNil(t, pol, "a NetworkPolicy selects the executor's pod")
			assert.Equal(t, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, pol.Spec.PolicyTypes)

			others := map[string]bool{}
			for _, p := range ctr.Ports {
				if p.Name != "livetv" {
					others[p.Name] = true
				}
			}
			require.NotEmpty(t, others)
			var guarded, open int
			for _, rule := range pol.Spec.Ingress {
				ports := map[string]bool{}
				for _, p := range rule.Ports {
					require.NotNil(t, p.Port)
					ports[p.Port.String()] = true
				}
				if len(rule.From) > 0 {
					guarded++
					assert.Equal(t, map[string]bool{"livetv": true}, ports, "only the tuner port is limited to its peers")
					// Exactly the default peer: Plex's pods in any namespace
					// (cluster-plex runs in its own, media on the owner's
					// cluster), by cluster-plex's label alone; kustomize's
					// includeSelectors labels would add clustarr's, which
					// no Plex pod carries.
					require.Len(t, rule.From, 1)
					require.NotNil(t, rule.From[0].PodSelector)
					assert.Equal(t, map[string]string{"app.kubernetes.io/component": "plex"}, rule.From[0].PodSelector.MatchLabels, "Plex's pods, by cluster-plex's label alone")
					require.NotNil(t, rule.From[0].NamespaceSelector, "in any namespace, not only clustarr's")
					assert.Empty(t, rule.From[0].NamespaceSelector.MatchLabels)
					assert.Empty(t, rule.From[0].NamespaceSelector.MatchExpressions)
				} else {
					open++
					assert.Equal(t, others, ports, "every other port of the executor stays open: %v", slices.Sorted(maps.Keys(others)))
				}
			}
			assert.Equal(t, 1, guarded, "one rule for the tuner port")
			assert.Equal(t, 1, open, "one rule for the executor's other ports")
		})
	}
}

func TestLiveTVDisabledRendersNoPolicyAndPortZero(t *testing.T) {
	r := installers(t, "--set", "livetv.enabled=false")[0]
	_, ctr := r.manager(t)
	assert.Empty(t, r.policies, "no NetworkPolicy")
	bind, _ := arg(ctr.Args, "livetv-bind-address")
	assert.Equal(t, "0", bind)
	_, ok := portNamed(ctr, "livetv")
	assert.False(t, ok, "no tuner port")
	for _, d := range r.deployments {
		assert.NotEqual(t, "livetv", d.Spec.Template.Labels["app.kubernetes.io/component"], "no executor")
	}
	for _, s := range r.services {
		assert.False(t, strings.HasSuffix(s.Name, "livetv"), "no livetv Service: %s", s.Name)
	}
}

func TestBothInstallersLiveTVArgsParseAsTheManager(t *testing.T) {
	for _, r := range installers(t) {
		t.Run(r.name, func(t *testing.T) {
			_, ctr := r.manager(t)
			var args []string
			for _, a := range ctr.Args {
				if strings.HasPrefix(a, "--livetv-") {
					args = append(args, a)
				}
			}
			require.Len(t, args, 2)
			var got manager.Options
			cmd := manager.NewCommandWith(func(_ context.Context, o manager.Options) error { got = o; return nil })
			cmd.SetArgs(append(args, "--nats-url=nats://nats:4222", "--native-image=clustarr/native:dev", "--leader-election-namespace=clustarr-system"))
			require.NoError(t, cmd.Execute(), "the manager's own flag checks pass")
			bind, _ := arg(args, "livetv-bind-address")
			svc, _ := arg(args, "livetv-service")
			assert.Equal(t, manager.Options{LiveTVBindAddress: bind, LiveTVService: svc},
				manager.Options{LiveTVBindAddress: got.LiveTVBindAddress, LiveTVService: got.LiveTVService})
		})
	}
}
