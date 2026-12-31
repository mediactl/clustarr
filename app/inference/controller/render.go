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

package controller

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/binpath"
)

const (
	// Port is the port every model's engine listens on.
	Port = 8080

	// LabelComponent and ComponentModel mark a model's pod: the chart's
	// headless Service selects on them, whichever Models exist.
	LabelComponent = "app.kubernetes.io/component"
	ComponentModel = "model"
	// LabelModel names the Model a pod serves.
	LabelModel = "clustarr.io/model"

	// GPUResource is the extended resource a model's GPU is requested as.
	GPUResource corev1.ResourceName = "nvidia.com/gpu"

	// DefaultCacheSize is the weights claim's size for a Model whose
	// spec.cache names none (the CRD's own default for a cache that does).
	DefaultCacheSize = "100Gi"

	containerName = "engine"
	portName      = "http"
	// allLayers is the engine's --gpu-layers for every layer.
	allLayers  int32 = -1
	healthPath       = "/health"

	// cacheVolume is the weights claim of an hf:// source, mounted at
	// cacheMount, which the engine downloads into (--cache).
	cacheVolume = "models"
	cacheMount  = "/models"
	// weightsVolume is the claim a pvc:// source names, mounted read-only
	// at weightsMount.
	weightsVolume = "weights"
	weightsMount  = "/model"
	tmpVolume     = "tmp"
	tmpMount      = "/tmp"

	// podUID and podGID are the user the engine runs as: the model
	// image's.
	podUID int64 = 1000
	podGID int64 = 1000

	// startupFailures by startupPeriod is how long a first start may take
	// before the kubelet restarts the engine: two hours, for a download of
	// tens of gigabytes. spec.wakeDeadline, not this, is what reports a
	// model as Failed.
	startupFailures      = 1440
	startupPeriodSeconds = 5
	readyPeriodSeconds   = 5
	livePeriodSeconds    = 30
	liveFailures         = 5
	probeTimeoutSeconds  = 5
	tokenEnv             = "HF_TOKEN"
	tokenSecretKey       = "token"
	endpointEnv          = "HF_ENDPOINT"

	// kernelCacheEnv and kernelCacheMaxEnv tell the NVIDIA driver where to
	// keep the kernels it compiles for a card the first time they run, and
	// how much of them. The engine's user has no home, so unset they are
	// kept nowhere and every wake compiles them again: 131 s for
	// Qwen4-35B-A3B on a T4, against 0.7 s kept. The weights' claim outlives
	// the pod; the hub writes nothing under a name with a leading dot.
	kernelCacheEnv        = "CUDA_CACHE_PATH"
	kernelCacheDir        = cacheMount + "/.cuda"
	kernelCacheMaxEnv     = "CUDA_CACHE_MAXSIZE"
	kernelCacheMax        = "4294967296"
	hfScheme, claimScheme = "hf://", "pvc://"
)

// Runtime is what the manager's flags give every model's pod.
type Runtime struct {
	// Image is the engine's image (--model-image).
	Image string
	// Service is the chart's headless Service every model's pod is under
	// (--model-service).
	Service string
	// HubEndpoint is the hub an hf:// source is downloaded from
	// (--model-hub-endpoint); empty is huggingface.co.
	HubEndpoint string
}

// Source is a Model's spec.source, parsed.
type Source struct {
	// HF is "<owner>/<repository>[:<quant>]" of an hf:// source.
	HF string
	// Claim and Path are a pvc:// source's claim and the file on it.
	Claim, Path string
}

// ParseSource reads spec.source. The CRD's pattern admits nothing this
// refuses; a Model built in a test reaches it without the apiserver.
func ParseSource(s string) (Source, error) {
	switch {
	case strings.HasPrefix(s, hfScheme):
		repo := strings.TrimPrefix(s, hfScheme)
		if owner, name, ok := strings.Cut(repo, "/"); !ok || owner == "" || name == "" {
			return Source{}, fmt.Errorf("source %q: want hf://<owner>/<repository>[:<quant>]", s)
		}
		return Source{HF: repo}, nil
	case strings.HasPrefix(s, claimScheme):
		claim, path, ok := strings.Cut(strings.TrimPrefix(s, claimScheme), "/")
		if !ok || claim == "" || path == "" {
			return Source{}, fmt.Errorf("source %q: want pvc://<claim>/<path to a .gguf file>", s)
		}
		return Source{Claim: claim, Path: path}, nil
	}
	return Source{}, fmt.Errorf("source %q: want hf:// or pvc://", s)
}

// WorkloadName is the StatefulSet of the Model name; its one pod is
// PodName.
func WorkloadName(name string) string { return "model-" + name }

// PodName is the one pod of the Model name.
func PodName(name string) string { return WorkloadName(name) + "-0" }

// ClaimName is the weights claim of the Model name.
func ClaimName(name string) string { return "model-" + name }

// URL is where the Model name answers while it is Ready: its pod's own
// name under the headless Service, so one Service of the chart serves
// every model.
func URL(name, namespace, service string) string {
	return fmt.Sprintf("http://%s.%s.%s.svc:%d", PodName(name), service, namespace, Port)
}

// selectorLabels is the StatefulSet's selector and its pods' labels.
func selectorLabels(m *clustarrv1.Model) map[string]string {
	return map[string]string{LabelComponent: ComponentModel, LabelModel: m.Name}
}

// Args is the engine's argument line (cmd/model): what spec says, one
// --flag=value a word. A setting left unset is not written, and the engine's
// default stands, but the GPU layers: they follow spec.gpu.
func Args(m *clustarrv1.Model, src Source) []string {
	args := []string{"--bind-address=:" + strconv.Itoa(Port), "--name=" + m.Name}
	if src.HF != "" {
		args = append(args, "--source="+hfScheme+src.HF, "--cache="+cacheMount)
	} else {
		args = append(args, "--file="+weightsMount+"/"+src.Path)
	}
	number := func(flag string, n int32) {
		args = append(args, flag+"="+strconv.Itoa(int(n)))
	}
	s := &m.Spec
	if s.ContextTokens > 0 {
		number("--context-tokens", s.ContextTokens)
	}
	if s.Slots > 1 {
		number("--slots", s.Slots)
	}
	if s.Threads > 0 {
		number("--threads", s.Threads)
	}
	switch {
	case s.GPULayers != nil:
		number("--gpu-layers", *s.GPULayers)
	case s.GPU != nil:
		number("--gpu-layers", allLayers)
	default:
		number("--gpu-layers", 0)
	}
	if s.CPUExpertLayers > 0 {
		number("--cpu-expert-layers", s.CPUExpertLayers)
	}
	for _, p := range s.CPUTensors {
		args = append(args, "--cpu-tensor="+p)
	}
	if s.LazyLoad != "" {
		args = append(args, "--lazy="+strings.ToLower(string(s.LazyLoad)))
	}
	return args
}

// BuildClaim renders the weights claim of an hf:// Model.
func BuildClaim(m *clustarrv1.Model, owner *metav1ac.OwnerReferenceApplyConfiguration) *corev1ac.PersistentVolumeClaimApplyConfiguration {
	size := resource.MustParse(DefaultCacheSize)
	spec := corev1ac.PersistentVolumeClaimSpec().WithAccessModes(corev1.ReadWriteOnce)
	if c := m.Spec.Cache; c != nil {
		if !c.Size.IsZero() {
			size = c.Size
		}
		if c.StorageClassName != nil {
			spec = spec.WithStorageClassName(*c.StorageClassName)
		}
	}
	spec = spec.WithResources(corev1ac.VolumeResourceRequirements().WithRequests(corev1.ResourceList{corev1.ResourceStorage: size}))
	return corev1ac.PersistentVolumeClaim(ClaimName(m.Name), m.Namespace).
		WithLabels(selectorLabels(m)).
		WithOwnerReferences(owner).
		WithSpec(spec)
}

// BuildStatefulSet renders the Model's workload at replicas: one engine
// pod or none. It is a whole declaration: every field the model
// controller owns of it is here each time.
func BuildStatefulSet(m *clustarrv1.Model, src Source, replicas int32, rt Runtime, owner *metav1ac.OwnerReferenceApplyConfiguration) *appsv1ac.StatefulSetApplyConfiguration {
	labels := selectorLabels(m)
	podLabels := map[string]string{"app.kubernetes.io/name": "clustarr"}
	maps.Copy(podLabels, labels)
	spec := appsv1ac.StatefulSetSpec().
		WithReplicas(replicas).
		WithServiceName(rt.Service).
		WithSelector(metav1ac.LabelSelector().WithMatchLabels(labels)).
		// Parallel: with the default policy a pod that never becomes ready
		// (a wrong argument) is never replaced by the template that fixes
		// it. With one replica nothing else follows from it: the old pod is
		// still stopped before the new one starts.
		WithPodManagementPolicy(appsv1.ParallelPodManagement).
		WithTemplate(corev1ac.PodTemplateSpec().WithLabels(podLabels).WithSpec(podSpec(m, src, rt)))
	return appsv1ac.StatefulSet(WorkloadName(m.Name), m.Namespace).
		WithLabels(labels).
		WithOwnerReferences(owner).
		WithSpec(spec)
}

func podSpec(m *clustarrv1.Model, src Source, rt Runtime) *corev1ac.PodSpecApplyConfiguration {
	volumes := []*corev1ac.VolumeApplyConfiguration{
		corev1ac.Volume().WithName(tmpVolume).WithEmptyDir(corev1ac.EmptyDirVolumeSource()),
	}
	mounts := []*corev1ac.VolumeMountApplyConfiguration{
		corev1ac.VolumeMount().WithName(tmpVolume).WithMountPath(tmpMount),
	}
	if src.HF != "" {
		volumes = append(volumes, corev1ac.Volume().WithName(cacheVolume).WithPersistentVolumeClaim(
			corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(ClaimName(m.Name))))
		mounts = append(mounts, corev1ac.VolumeMount().WithName(cacheVolume).WithMountPath(cacheMount))
	} else {
		volumes = append(volumes, corev1ac.Volume().WithName(weightsVolume).WithPersistentVolumeClaim(
			corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(src.Claim).WithReadOnly(true)))
		mounts = append(mounts, corev1ac.VolumeMount().WithName(weightsVolume).WithMountPath(weightsMount).WithReadOnly(true))
	}
	var env []*corev1ac.EnvVarApplyConfiguration
	if rt.HubEndpoint != "" && src.HF != "" {
		env = append(env, corev1ac.EnvVar().WithName(endpointEnv).WithValue(rt.HubEndpoint))
	}
	if ref := m.Spec.SourceSecretRef; ref != nil && src.HF != "" {
		env = append(env, corev1ac.EnvVar().WithName(tokenEnv).WithValueFrom(corev1ac.EnvVarSource().
			WithSecretKeyRef(corev1ac.SecretKeySelector().WithName(ref.Name).WithKey(tokenSecretKey))))
	}
	if m.Spec.GPU != nil && src.HF != "" {
		env = append(env,
			corev1ac.EnvVar().WithName(kernelCacheEnv).WithValue(kernelCacheDir),
			corev1ac.EnvVar().WithName(kernelCacheMaxEnv).WithValue(kernelCacheMax))
	}
	health := func() *corev1ac.ProbeApplyConfiguration {
		return corev1ac.Probe().
			WithHTTPGet(corev1ac.HTTPGetAction().WithPath(healthPath).WithPort(intstr.FromString(portName))).
			WithTimeoutSeconds(probeTimeoutSeconds)
	}
	container := corev1ac.Container().
		WithName(containerName).
		WithImage(rt.Image).
		WithCommand(binpath.Model).
		WithArgs(Args(m, src)...).
		WithEnv(env...).
		WithPorts(corev1ac.ContainerPort().WithName(portName).WithContainerPort(Port).WithProtocol(corev1.ProtocolTCP)).
		WithVolumeMounts(mounts...).
		WithResources(resources(m)).
		WithStartupProbe(health().WithPeriodSeconds(startupPeriodSeconds).WithFailureThreshold(startupFailures)).
		WithReadinessProbe(health().WithPeriodSeconds(readyPeriodSeconds)).
		WithLivenessProbe(health().WithPeriodSeconds(livePeriodSeconds).WithFailureThreshold(liveFailures)).
		WithSecurityContext(corev1ac.SecurityContext().
			WithAllowPrivilegeEscalation(false).
			WithCapabilities(corev1ac.Capabilities().WithDrop("ALL")))

	spec := corev1ac.PodSpec().
		WithContainers(container).
		WithVolumes(volumes...).
		WithRestartPolicy(corev1.RestartPolicyAlways).
		// A Service's variables are read by nothing here, and llama.cpp's
		// libraries read settings from their environment.
		WithEnableServiceLinks(false).
		WithAutomountServiceAccountToken(false).
		WithSecurityContext(corev1ac.PodSecurityContext().
			WithRunAsNonRoot(true).
			WithRunAsUser(podUID).
			WithRunAsGroup(podGID).
			WithFSGroup(podGID).
			WithFSGroupChangePolicy(corev1.FSGroupChangeOnRootMismatch).
			WithSeccompProfile(corev1ac.SeccompProfile().WithType(corev1.SeccompProfileTypeRuntimeDefault)))
	if g := m.Spec.GPU; g != nil && g.RuntimeClassName != "" {
		spec = spec.WithRuntimeClassName(g.RuntimeClassName)
	}
	p := m.Spec.Placement
	if len(p.NodeSelector) > 0 {
		spec = spec.WithNodeSelector(p.NodeSelector)
	}
	if p.PriorityClassName != "" {
		spec = spec.WithPriorityClassName(p.PriorityClassName)
	}
	for i := range p.Tolerations {
		spec = spec.WithTolerations(toleration(&p.Tolerations[i]))
	}
	return spec
}

// resources is spec.resources with the GPU, which a pod asks for as a
// limit the request follows.
func resources(m *clustarrv1.Model) *corev1ac.ResourceRequirementsApplyConfiguration {
	requests, limits := corev1.ResourceList{}, corev1.ResourceList{}
	maps.Copy(requests, m.Spec.Resources.Requests)
	maps.Copy(limits, m.Spec.Resources.Limits)
	if g := m.Spec.GPU; g != nil {
		n := max(g.Count, 1)
		q := *resource.NewQuantity(int64(n), resource.DecimalSI)
		requests[GPUResource], limits[GPUResource] = q, q
	}
	rr := corev1ac.ResourceRequirements()
	if len(requests) > 0 {
		rr = rr.WithRequests(requests)
	}
	if len(limits) > 0 {
		rr = rr.WithLimits(limits)
	}
	return rr
}

func toleration(t *corev1.Toleration) *corev1ac.TolerationApplyConfiguration {
	ac := corev1ac.Toleration()
	if t.Key != "" {
		ac = ac.WithKey(t.Key)
	}
	if t.Operator != "" {
		ac = ac.WithOperator(t.Operator)
	}
	if t.Value != "" {
		ac = ac.WithValue(t.Value)
	}
	if t.Effect != "" {
		ac = ac.WithEffect(t.Effect)
	}
	if t.TolerationSeconds != nil {
		ac = ac.WithTolerationSeconds(*t.TolerationSeconds)
	}
	return ac
}
