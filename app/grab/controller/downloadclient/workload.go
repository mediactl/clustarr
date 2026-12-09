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

package downloadclient

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/version"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"

	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/binpath"
	"github.com/mediactl/clustarr/pkg/placement"
)

// Labels the engine workload and its pods carry. labelClient uses the
// DownloadClient's own group as its prefix, so
// "kubectl get pods -l download.clustarr.io/client=X" names a client's engines.
const (
	labelComponent  = "app.kubernetes.io/component"
	labelClient     = "download.clustarr.io/client"
	componentEngine = "grab-engine"
	// loggingVolumeName is the logging ConfigMap volume ([EngineRuntime.loggingVolume]).
	loggingVolumeName = "logging"

	// dataVolumeName, scratchVolumeName and tmpVolumeName are the pod-local
	// volume names; they say nothing about the PVC or emptyDir backing them.
	dataVolumeName    = "data"
	scratchVolumeName = "scratch"
	tmpVolumeName     = "tmp"

	// tmpDir is an emptyDir because the root filesystem is read-only (see
	// containerSecurityContextAC): nothing in either engine writes there
	// today -- anacrolix keeps its piece-completion database beside the data
	// under /data, and the usenet engine's part files, par2 repair and
	// unpack all work under its scratch dir and /data -- but SQLite (the
	// cgo build's piece completion) and anything calling os.TempDir fall
	// back to /tmp, and an unwritable /tmp fails at runtime, on a real node,
	// where no test sees it. Every Deployment mounts one for the same reason.
	tmpDir = "/tmp"

	// podUID and podGID are the identity every engine pod runs as: the
	// clustarr user images/Dockerfile.media creates (USER 1000:1000), and the
	// runAsUser/runAsGroup/fsGroup every Deployment under config/manager
	// sets, grab's own included -- so an engine's files on /data belong
	// to the same group every other service reads and rewrites them as
	// (§11). TestEnginePodSecurityMatchesTheDeployment holds the engine pods
	// to config/manager/grab.yaml.
	podUID = int64(1000)
	podGID = int64(1000)

	// engineContainerName is the one container every engine pod runs.
	engineContainerName = "engine"

	// defaultScratchSize backs an emptyDir when UsenetSpec.Scratch is unset;
	// ScratchSpec.SizeLimit's own kubebuilder default is "50Gi", restated here
	// because that default fills only an ABSENT field: a DownloadClient
	// created by a Go client always carries sizeLimit "0", so the apiserver
	// never defaults it, and neither does an in-memory object in a unit test.
	defaultScratchSize = downloadv1alpha1.DefaultScratchSizeLimit

	// defaultListenPort mirrors TorrentSpec.ListenPort's kubebuilder default,
	// for the same reason.
	defaultListenPort = 42069
)

// EngineRuntime is what every engine pod needs from the controller's own
// process, beyond what its DownloadClient says, to run at all on a real
// cluster. Every field was missing until X14, and none of the gaps was
// visible to a test: envtest schedules no pods.
//
//   - ServiceAccountName: the engine reads its DownloadClient and watches,
//     updates and finalizes its Downloads. With no serviceAccountName the pod
//     ran as the namespace's "default" account, which nothing binds, and was
//     denied every one of those calls. Both installers create this account
//     and bind it to the engine's own generated ClusterRole
//     (config/rbac/grab_engine_role.yaml, from app/grab/engine's markers).
//   - NATSURL: the engine publishes download events and progress on the bus,
//     and its --nats-url default names a Service the installers do not
//     create; the controller hands on its own $NATS_URL.
//   - Umask: design §11's UMASK 002, for what a torrent engine writes under
//     /data -- the same pass-through transcode gives its transcode Jobs.
//
// POD_NAMESPACE and POD_NAME need no field: they are the downward API, set
// on every engine container. POD_NAMESPACE is how an engine finds its
// DownloadClient at all, and POD_NAME is how a torrent replica learns its
// ordinal (torrent.EngineIdentity, spec §3.5.5).
//
// There is no single-node switch: an engine never ensures the topology. It
// waits for the manager to create it (busconn.AwaitTopology, spec §3.5.5).
//
// TorrentMemoryLimit and UsenetMemoryLimit are the memory limit an engine
// pod of each protocol gets when its DownloadClient's spec.resources sets
// none (--engine-memory-limit-torrent, --engine-memory-limit-usenet); zero is
// [DefaultTorrentMemoryLimit] or [DefaultUsenetMemoryLimit]. A direct
// engine's is DirectMemoryLimit, which no flag sets: zero is
// [DefaultDirectMemoryLimit], and a DownloadClient that needs another names
// it in spec.resources. See [engineResources].
type EngineRuntime struct {
	ServiceAccountName string
	NATSURL            string
	Umask              string

	// PlainMetrics serves the engine's metrics port as plain HTTP
	// (--metrics-secure=false), as the manager's own; zero keeps HTTPS.
	PlainMetrics bool

	TorrentMemoryLimit resource.Quantity
	UsenetMemoryLimit  resource.Quantity
	DirectMemoryLimit  resource.Quantity

	// WorkerPlacement is the workers placement profile every engine pod
	// carries as a required node affinity, beside the DownloadClient's own
	// nodeSelector (control-plane placement design §5.6). Zero places nothing.
	WorkerPlacement placement.Profile

	// LoggingConfigMap names the logging ConfigMap (the installers'
	// <release>-logging) every engine pod mounts read-only at
	// [logging.DefaultConfigDir], optional so an engine in a namespace
	// without it still starts on the defaults (structured-logging design
	// §6). Empty mounts nothing.
	LoggingConfigMap string
}

// loggingVolume is the optional ConfigMap volume for rt.LoggingConfigMap,
// nil when none is named. It is mounted as a directory, never a subPath: a
// subPath mount never receives the ConfigMap's updates, and the live level
// knob would do nothing.
func (rt EngineRuntime) loggingVolume() *corev1ac.VolumeApplyConfiguration {
	if rt.LoggingConfigMap == "" {
		return nil
	}
	return corev1ac.Volume().WithName(loggingVolumeName).WithConfigMap(
		corev1ac.ConfigMapVolumeSource().WithName(rt.LoggingConfigMap).WithOptional(true))
}

// loggingMount is the read-only mount of [EngineRuntime.loggingVolume] at
// [logging.DefaultConfigDir], nil when no ConfigMap is named.
func (rt EngineRuntime) loggingMount() *corev1ac.VolumeMountApplyConfiguration {
	if rt.LoggingConfigMap == "" {
		return nil
	}
	return corev1ac.VolumeMount().WithName(loggingVolumeName).WithMountPath(logging.DefaultConfigDir).WithReadOnly(true)
}

// podLabels are the pod template's labels: the selector's plus the
// recommended name and version labels the chart's pods carry, the version
// the tag of the image the pod runs (version.ImageTag; none for an untagged
// image), which a log store reads as the build. Never the manager's own
// build, which would roll every engine on a manager-only deploy, and never
// the selector's, which a StatefulSet cannot change.
func podLabels(selector map[string]string, image string) map[string]string {
	labels := make(map[string]string, len(selector)+2)
	for k, v := range selector {
		labels[k] = v
	}
	labels["app.kubernetes.io/name"] = "clustarr"
	if tag := version.ImageTag(image); tag != "" {
		labels["app.kubernetes.io/version"] = tag
	}
	return labels
}

// The engines' default memory limits, the manager's
// --engine-memory-limit-torrent and --engine-memory-limit-usenet defaults.
// Without a limit an engine had no GOMEMLIMIT either, and Go's collector,
// pacing only on GOGC, let garbage grow with the transfers: a usenet engine
// reached 20.7 GiB on a host with 5 GB free (smoke finding O9), and with an
// 8Gi limit (GOMEMLIMIT 6.4 GB) the same load plateaued near 5.5 GB. The
// engine now takes 90% of its limit as its Go memory limit
// (github.com/KimMachineGun/automemlimit's default).
//
//   - usenet, 8Gi: ten concurrent transfers over up to 160 NNTP
//     connections, each pipelining articles of ~750 KB through yEnc decode,
//     plus assembly and rardecode buffers -- several GiB under load is the
//     working set, not a leak (the live plateau above). par2 repairs run in
//     child processes (pkg/par2child) outside the Go heap, so the limit
//     leaves them the tenth the Go memory limit does not take.
//   - torrent, 2Gi: anacrolix keeps per-torrent piece bitmaps and per-peer
//     request state (docs/research/download.md: realistic for hundreds of
//     torrents per pod, design §12's ceiling is 500) and at most
//     MaxUnverifiedBytes (64 MiB) of unhashed chunks; piece data goes to
//     files under /data, not the heap. It holds memory after Drop
//     (anacrolix/torrent#930), which is what a GOMEMLIMIT reclaims.
//   - direct, 512Mi: a handful of HTTP bodies streamed to disk through one
//     copy buffer each, an MD5 over the file as it is read back, and a
//     download page of at most a few hundred KiB; nothing grows with a
//     file's size.
const (
	DefaultTorrentMemoryLimit = "2Gi"
	DefaultUsenetMemoryLimit  = "8Gi"
	DefaultDirectMemoryLimit  = "512Mi"
)

// defaultEngineMemoryRequest is the memory request an engine given a
// default limit asks for, capped at that limit: an idle engine's footprint.
// Left unset the apiserver would copy the limit into the request, and an
// 8Gi request reserves most of a small node for a pod that idles far below
// it, or leaves it unschedulable there.
const defaultEngineMemoryRequest = "512Mi"

// DefaultEngineServiceAccount is the ServiceAccount the installers create
// for the engine pods and bind to the engine role. The chart's is
// "<release fullname>-grab-engine", which the manager's
// --engine-service-account ($CLUSTARR_ENGINE_SERVICE_ACCOUNT) carries.
const DefaultEngineServiceAccount = "grab-engine"

// engineResources is an engine container's resources: dc's spec.resources
// as they are when they set a memory limit; otherwise with defaultLimit (the
// protocol's, from [EngineRuntime]) as the memory limit -- or the
// DownloadClient's own memory request when that is higher, since the
// apiserver refuses a limit below the request -- and, when it sets no memory
// request, [defaultEngineMemoryRequest] capped at that limit. Everything
// else in spec.resources is carried as it is.
func engineResources(dc *downloadv1alpha1.DownloadClient, defaultLimit resource.Quantity) corev1.ResourceRequirements {
	rr := *dc.Spec.Resources.DeepCopy()
	if limit, ok := rr.Limits[corev1.ResourceMemory]; ok && !limit.IsZero() {
		return rr
	}
	limit := defaultLimit.DeepCopy()
	request, asked := rr.Requests[corev1.ResourceMemory]
	asked = asked && !request.IsZero()
	if asked && request.Cmp(limit) > 0 {
		limit = request.DeepCopy()
	}
	if rr.Limits == nil {
		rr.Limits = corev1.ResourceList{}
	}
	rr.Limits[corev1.ResourceMemory] = limit
	if !asked {
		request = resource.MustParse(defaultEngineMemoryRequest)
		if request.Cmp(limit) > 0 {
			request = limit.DeepCopy()
		}
		if rr.Requests == nil {
			rr.Requests = corev1.ResourceList{}
		}
		rr.Requests[corev1.ResourceMemory] = request
	}
	return rr
}

// memoryLimitOr is q, or the parsed fallback when q is zero.
func memoryLimitOr(q resource.Quantity, fallback string) resource.Quantity {
	if q.IsZero() {
		return resource.MustParse(fallback)
	}
	return q
}

// engineEnv is every engine container's environment: POD_NAMESPACE and
// POD_NAME always, then whatever of rt the controller has. No AUTOMEMLIMIT:
// the engine takes automemlimit's default, 90% of the container's memory
// limit ([engineResources], which always sets one), as its Go memory limit
// at start.
func engineEnv(rt EngineRuntime) []*corev1ac.EnvVarApplyConfiguration {
	env := []*corev1ac.EnvVarApplyConfiguration{
		corev1ac.EnvVar().WithName("POD_NAMESPACE").WithValueFrom(corev1ac.EnvVarSource().
			WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("metadata.namespace"))),
		corev1ac.EnvVar().WithName("POD_NAME").WithValueFrom(corev1ac.EnvVarSource().
			WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("metadata.name"))),
	}
	if rt.NATSURL != "" {
		env = append(env, corev1ac.EnvVar().WithName("NATS_URL").WithValue(rt.NATSURL))
	}
	if rt.Umask != "" {
		env = append(env, corev1ac.EnvVar().WithName("UMASK").WithValue(rt.Umask))
	}
	return env
}

// engineWorkloadName is spec §6.3's `<downloadclient>-engine` naming: the
// StatefulSet a DownloadClient owns.
//
// It does not guard against the 63-character DNS label limit a StatefulSet's
// pod names ("<name>-<ordinal>") must fit. Kubernetes' own object-name
// validation already allows names longer than that for the DownloadClient
// itself, so a StatefulSet whose name plus "-engine-<ordinal>" exceeds 63
// characters is rejected by the apiserver at apply time, surfacing as a
// reconcile error rather than something this function catches early. Adding
// truncation would need a collision-safe scheme (a hash suffix, as
// k8s.HashSuffix uses elsewhere) and is not exercised by anything in scope for
// this task.
func engineWorkloadName(clientName string) string {
	return clientName + "-engine"
}

// scratchClaimName is the companion PersistentVolumeClaim a usenet client
// gets when UsenetSpec.Scratch.StorageClassName is set.
func scratchClaimName(clientName string) string {
	return clientName + "-scratch"
}

// selectorLabels is both the StatefulSet/Deployment selector and the pod
// template's labels -- Kubernetes requires the two to match, and computing
// them once keeps that true by construction rather than by two call sites
// agreeing.
func selectorLabels(dc *downloadv1alpha1.DownloadClient) map[string]string {
	return map[string]string{
		labelComponent: componentEngine,
		labelClient:    dc.Name,
	}
}

// torrentReplicas is spec.replicas, floored at 1. DownloadClientSpec.Replicas
// carries a kubebuilder:default=1 the apiserver's structural defaulting
// applies on every object that reaches it through the API -- but a unit test
// building a DownloadClient in memory, never Created against an apiserver,
// sees the Go zero value instead, so the floor is restated here rather than
// trusted to have already happened.
func torrentReplicas(dc *downloadv1alpha1.DownloadClient) int32 {
	if dc.Spec.Replicas < 1 {
		return 1
	}
	return dc.Spec.Replicas
}

// directReplicas is a direct client's engine count: one. Its transfers are
// a few small files at a time, and the sites it fetches from count requests
// by address, so a second engine would only halve what each may ask.
const directReplicas int32 = 1

// usenetFleet reports a usenet client that may run more than one engine:
// spec.replicas above one, or usenet.autoscale. Its engines each need a
// working area of their own; a single engine keeps the one it has always
// had, whatever its placement.
func usenetFleet(dc *downloadv1alpha1.DownloadClient) bool {
	return dc.Spec.Usenet != nil && (dc.Spec.Replicas > 1 || dc.Spec.Usenet.Autoscale != nil)
}

// lateBinding reports a usenet client whose downloads are assigned to an
// engine only when it has a transfer slot for them (spec 2026-11-27 §7): a
// fleet, or one with a bandwidth budget. A single engine without one is
// handed every download at once and queues them itself, as before.
func lateBinding(dc *downloadv1alpha1.DownloadClient) bool {
	return dc.Spec.Usenet != nil && (usenetFleet(dc) || dc.Spec.Usenet.Bandwidth != nil)
}

// resourceRequirementsAC renders a native corev1.ResourceRequirements (the
// type DownloadClientSpec.Resources actually is -- there is no apply
// configuration for it to begin with) as the apply configuration a container
// needs. Limits and Requests are the same corev1.ResourceList in both the
// native and apply-configuration shape, so this is a direct carry, not a
// field-by-field conversion; each is sent only when non-empty so a client
// with no resources set gets a container with no resources block, rather than
// one with two empty maps.
func resourceRequirementsAC(rr corev1.ResourceRequirements) *corev1ac.ResourceRequirementsApplyConfiguration {
	ac := corev1ac.ResourceRequirements()
	if len(rr.Requests) > 0 {
		ac = ac.WithRequests(rr.Requests)
	}
	if len(rr.Limits) > 0 {
		ac = ac.WithLimits(rr.Limits)
	}
	return ac
}

// tolerationsAC converts DownloadClientSpec.Tolerations, a plain
// []corev1.Toleration, into the apply-configuration form field by field; the
// two types share no representation the way ResourceList does.
func tolerationsAC(ts []corev1.Toleration) []*corev1ac.TolerationApplyConfiguration {
	out := make([]*corev1ac.TolerationApplyConfiguration, 0, len(ts))
	for _, t := range ts {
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
		out = append(out, ac)
	}
	return out
}

// podSecurityContextAC is the pod half of the security settings every
// Deployment under config/manager carries, and transcode's transcode Jobs
// with them: non-root as the image's clustarr user, the RuntimeDefault
// seccomp profile, and fsGroup on the RWX /data volume (and the usenet
// scratch claim) with OnRootMismatch, so a large library is not re-chowned
// on every engine start. Until X16 an engine pod had none of it: it ran as
// whatever the image said, unconfined, with no fsGroup on the volume its
// downloads land on.
func podSecurityContextAC() *corev1ac.PodSecurityContextApplyConfiguration {
	return corev1ac.PodSecurityContext().
		WithRunAsNonRoot(true).
		WithRunAsUser(podUID).
		WithRunAsGroup(podGID).
		WithFSGroup(podGID).
		WithFSGroupChangePolicy(corev1.FSGroupChangeOnRootMismatch).
		WithSeccompProfile(corev1ac.SeccompProfile().WithType(corev1.SeccompProfileTypeRuntimeDefault))
}

// containerSecurityContextAC is the container half: no privilege
// escalation, every capability dropped, and a read-only root filesystem.
// Each engine writes only to volumes -- /data (the transfers, the torrent
// engine's re-attach state and piece completion), the usenet engine's
// scratch dir, and /tmp -- and the torrent engine's peer port is the
// DownloadClient's listenPort, 42069 by default, unprivileged, so dropping
// NET_BIND_SERVICE with the rest costs nothing unless an operator picks a
// port below 1024.
func containerSecurityContextAC() *corev1ac.SecurityContextApplyConfiguration {
	return corev1ac.SecurityContext().
		WithAllowPrivilegeEscalation(false).
		WithReadOnlyRootFilesystem(true).
		WithCapabilities(corev1ac.Capabilities().WithDrop("ALL"))
}

// podSpecAC assembles the PodSpec every engine pod shares: the one container
// callers pass in, the shared /data volume every grab pod mounts (§6.3;
// config/manager/grab.yaml mounts the same "clustarr-data" claim on the
// controller Deployment), whatever extra volumes the caller needs (usenet's
// scratch volume), the /tmp emptyDir the read-only root filesystem needs,
// the pod security context, spec.nodeSelector and spec.tolerations.
func podSpecAC(dc *downloadv1alpha1.DownloadClient, container *corev1ac.ContainerApplyConfiguration, dataClaimName string, rt EngineRuntime, extraVolumes ...*corev1ac.VolumeApplyConfiguration) *corev1ac.PodSpecApplyConfiguration {
	volumes := []*corev1ac.VolumeApplyConfiguration{
		corev1ac.Volume().WithName(dataVolumeName).WithPersistentVolumeClaim(
			corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(dataClaimName)),
	}
	for _, v := range extraVolumes {
		if v != nil { // a usenet client working on the data mount has no scratch volume
			volumes = append(volumes, v)
		}
	}
	volumes = append(volumes, corev1ac.Volume().WithName(tmpVolumeName).WithEmptyDir(corev1ac.EmptyDirVolumeSource()))
	if v := rt.loggingVolume(); v != nil {
		volumes = append(volumes, v)
	}

	spec := corev1ac.PodSpec().
		WithSecurityContext(podSecurityContextAC()).
		WithContainers(container).
		WithVolumes(volumes...).
		WithRestartPolicy(corev1.RestartPolicyAlways)
	if rt.ServiceAccountName != "" {
		spec = spec.WithServiceAccountName(rt.ServiceAccountName)
	}
	if len(dc.Spec.NodeSelector) > 0 {
		spec = spec.WithNodeSelector(dc.Spec.NodeSelector)
	}
	if tols := tolerationsAC(dc.Spec.Tolerations); len(tols) > 0 {
		spec = spec.WithTolerations(tols...)
	}
	rt.WorkerPlacement.ApplyAC(spec)
	return spec
}

func podTemplateAC(configHash, image string, labels map[string]string, spec *corev1ac.PodSpecApplyConfiguration) *corev1ac.PodTemplateSpecApplyConfiguration {
	return corev1ac.PodTemplateSpec().
		WithLabels(podLabels(labels, image)).
		WithAnnotations(map[string]string{EngineConfigHashAnnotation: configHash}).
		WithSpec(spec)
}

// EngineConfigHashAnnotation is the engine pod template's annotation holding
// [engineConfigHash]: a hash of every DownloadClient setting an engine reads
// once, at start. Changing one of those settings changes the pod template,
// so the StatefulSet or Deployment rolls its pods and each engine starts
// again with the new value -- the Deployment-annotation idiom for "restart
// on a config change". Before it, stallTimeout, downloadTimeout, the usenet
// providers and the rest took effect only when an engine happened to restart.
const EngineConfigHashAnnotation = "download.clustarr.io/engine-config-hash"

// engineConfigHash hashes what the engine for dc reads at start
// ([engineStartConfig]), with secrets the digest of each Secret it reads
// ([Reconciler.secretDigests]: the usenet providers', or the torrent proxy's).
// JSON is a stable encoding here: struct fields render in declaration order
// and map keys sorted.
func engineConfigHash(dc *downloadv1alpha1.DownloadClient, secrets map[string]string) string {
	raw, err := json.Marshal(engineStartConfig(dc, secrets))
	if err != nil {
		// Every type in it is a plain API type, which always marshals.
		panic(fmt.Sprintf("downloadclient: marshal engine config: %v", err))
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// engineStartConfig is what the engine for dc reads once, at start
// (app/grab/run.go's setupTorrentEngine and app/grab/engine/usenet.BuildClient):
//
//   - torrent: spec.torrent, less seed and removeCompleted. The engine reads
//     those two on every reconcile, so a change to them applies without a
//     restart, and restarting every ordinal for one would cost each torrent
//     its peers for nothing. Everything else in TorrentSpec is start-time --
//     listenPort, enableDHT, stallTimeout -- or not read yet, and a field
//     added later rolls the engine until someone decides otherwise, which is
//     the safe default.
//   - usenet: spec.usenet (providers and their connection pools,
//     post-processing, pre-check, the health floor and action,
//     propagationDelay, downloadTimeout), less bandwidth and autoscale, and
//     spec.categories, which the usenet engine resolves once at construction.
//   - direct: spec.direct (maxActive, maxFileSize, sourceTimeout, the
//     working area and publishDir), less stallTimeout and downloadTimeout.
//
// The usenet providers' Secrets, and the torrent proxy's, are read at start too, so their data is in
// the hash as well, one digest per Secret: a rotated password restarts the
// engine like any spec change, at the next reconcile (Z1 follow-up; see
// [Reconciler.secretDigests] for how they are read, and why they are not
// watched).
//
// It deliberately leaves out what already changes the pod template on its
// own (resources, nodeSelector, tolerations) and what no engine reads
// (enabled, priority, replicas).
func engineStartConfig(dc *downloadv1alpha1.DownloadClient, secrets map[string]string) any {
	switch {
	case dc.Spec.Torrent != nil:
		t := dc.Spec.Torrent.DeepCopy()
		t.Seed = nil
		t.RemoveCompleted = nil
		return struct {
			Torrent *downloadv1alpha1.TorrentSpec `json:"torrent"`
			Secrets map[string]string             `json:"secrets,omitempty"`
		}{t, secrets}
	case dc.Spec.Usenet != nil:
		// The bandwidth budget and the engine count are the controller's:
		// an engine is told its budget while it runs and never reads
		// either, so changing one restarts nothing.
		u := dc.Spec.Usenet.DeepCopy()
		u.Bandwidth = nil
		u.Autoscale = nil
		return struct {
			Usenet     *downloadv1alpha1.UsenetSpec `json:"usenet"`
			Categories map[string]string            `json:"categories,omitempty"`
			Secrets    map[string]string            `json:"secrets,omitempty"`
		}{u, dc.Spec.Categories, secrets}
	case dc.Spec.Direct != nil:
		// The stall and download timeouts are the manager's judgement on
		// the transfer record: the engine reads neither, so changing one
		// restarts nothing.
		d := dc.Spec.Direct.DeepCopy()
		d.StallTimeout = nil
		d.DownloadTimeout = nil
		return struct {
			Direct *downloadv1alpha1.DirectSpec `json:"direct"`
		}{d}
	default:
		return struct{}{}
	}
}

// EngineCommand is the argv an engine container runs (spec §3.5.5): the agent
// binary with one --domain, no shell. A torrent pod names its DownloadClient
// and derives its "<client>-<ordinal>" from $POD_NAME in Go
// (torrent.EngineIdentity), because a StatefulSet pod's ordinal is knowable
// only at the pod's own runtime; a usenet fleet's engines do the same, and
// a usenet client's one engine, and a direct client's, is named ordinal 0
// outright.
// Neither image has an ENTRYPOINT, so the container names its binary.
// cmd/agent's engine_argv_test parses exactly this output; the containers
// add EngineRuntime's metrics flag.
func EngineCommand(dc *downloadv1alpha1.DownloadClient, dataDir, scratchDir string) (command, args []string) {
	command = []string{binpath.Agent}
	if dc.Spec.Torrent != nil {
		args = []string{"--domain=torrent-engine", "--download-client=" + dc.Name, "--data-dir=" + dataDir}
		if sc := scratchSpec(dc); sc != nil {
			dir := scratchDir
			if sc.Path != "" {
				dir = sc.Path
			}
			args = append(args, "--scratch-dir="+dir)
		}
		return command, args
	}
	scratch, publish := engineDirs(dc, scratchDir)
	if dc.Spec.Direct != nil {
		// One engine, ordinal 0 (the CRD holds spec.replicas to one).
		args = []string{"--domain=direct-engine", "--engine=" + dc.Name + "-0", "--data-dir=" + dataDir, "--scratch-dir=" + scratch}
		if publish != "" {
			args = append(args, "--publish-dir="+publish)
		}
		return command, args
	}
	// One engine is ordinal 0 and is told so, as it always was: an engine
	// image a release behind the manager still starts. A fleet's engines
	// read their ordinal from $POD_NAME.
	identity := "--engine=" + dc.Name + "-0"
	if usenetFleet(dc) {
		identity = "--download-client=" + dc.Name
	}
	args = []string{"--domain=usenet-engine", identity, "--data-dir=" + dataDir, "--scratch-dir=" + scratch}
	if publish != "" {
		args = append(args, "--publish-dir="+publish)
	}
	return command, append(args, "--pprof-bind-address="+EnginePprofAddress)
}

// EngineMetricsPort is the port an engine serves controller-runtime's
// metrics on, k8s.DefaultMetricsBindAddress's. It is declared on the
// container because talos's Alloy scrapes declared pod ports: undeclared, no
// engine's memory was ever recorded (2026-10-15).
const EngineMetricsPort = 8443

// metrics is the engine container's metrics port, and the flag that serves
// it as plain HTTP when the manager serves its own that way.
func (rt EngineRuntime) metrics(args []string) ([]string, *corev1ac.ContainerPortApplyConfiguration) {
	if rt.PlainMetrics {
		args = append(args, "--metrics-secure=false")
	}
	return args, corev1ac.ContainerPort().WithName("metrics").WithContainerPort(EngineMetricsPort).WithProtocol(corev1.ProtocolTCP)
}

// EnginePprofAddress is where a usenet engine serves net/http/pprof: on the
// pod's loopback only, so it is reached through kubectl port-forward and
// never through a Service. A usenet engine's memory is its failure mode
// (2026-10-14: OOM-killed seventy times in six days), and a heap profile is
// the only way to tell its transfers, repairs and unpacks apart.
const EnginePprofAddress = "127.0.0.1:6060"

// torrentContainer builds the torrent engine's container. Its argv is
// [EngineCommand]'s: the pod derives its ordinal from $POD_NAME in Go, so no
// shell is involved.
func torrentContainer(dc *downloadv1alpha1.DownloadClient, image, dataDir, scratchDir string, rt EngineRuntime) *corev1ac.ContainerApplyConfiguration {
	// DownloadClientSpec's CEL rule guarantees spec.torrent is set whenever
	// protocol==torrent for any object that reached the apiserver, but this
	// still guards the nil case rather than dereferencing it directly: a unit
	// test builds a DownloadClient in memory, where CEL never runs.
	listenPort := int32(defaultListenPort)
	if dc.Spec.Torrent != nil && dc.Spec.Torrent.ListenPort != 0 {
		listenPort = dc.Spec.Torrent.ListenPort
	}
	mounts := []*corev1ac.VolumeMountApplyConfiguration{
		corev1ac.VolumeMount().WithName(dataVolumeName).WithMountPath(dataDir),
		corev1ac.VolumeMount().WithName(tmpVolumeName).WithMountPath(tmpDir),
	}
	// spec.torrent.scratch: the working area a torrent downloads in before
	// the engine moves it to publishDir. A path is a directory on the data
	// mount; every other placement is the scratch volume at scratchDir.
	if sc := scratchSpec(dc); sc != nil && sc.Path == "" {
		mounts = append(mounts, corev1ac.VolumeMount().WithName(scratchVolumeName).WithMountPath(scratchDir))
	}
	if m := rt.loggingMount(); m != nil {
		mounts = append(mounts, m)
	}
	cmd, args := EngineCommand(dc, dataDir, scratchDir)
	args, metricsPort := rt.metrics(args)
	rr := engineResources(dc, memoryLimitOr(rt.TorrentMemoryLimit, DefaultTorrentMemoryLimit))

	return corev1ac.Container().
		WithName(engineContainerName).
		WithImage(image).
		WithCommand(cmd...).
		WithArgs(args...).
		WithPorts(corev1ac.ContainerPort().
			WithName("peer").
			WithContainerPort(listenPort).
			WithProtocol(corev1.ProtocolTCP), metricsPort).
		WithEnv(engineEnv(rt)...).
		WithResources(resourceRequirementsAC(rr)).
		WithSecurityContext(containerSecurityContextAC()).
		WithVolumeMounts(mounts...)
}

// usenetContainer builds the usenet engine's container. Its argv is
// [EngineCommand]'s; NODE_NAME is how the engine names its node in its
// record, for the bandwidth budget the controller reads off that node.
func usenetContainer(dc *downloadv1alpha1.DownloadClient, image, dataDir, scratchDir string, rt EngineRuntime) *corev1ac.ContainerApplyConfiguration {
	scratch, _ := engineDirs(dc, scratchDir)
	cmd, args := EngineCommand(dc, dataDir, scratchDir)
	mounts := []*corev1ac.VolumeMountApplyConfiguration{
		corev1ac.VolumeMount().WithName(dataVolumeName).WithMountPath(dataDir),
	}
	if scratchVolume(dc) != nil || scratchPerReplica(dc) {
		mounts = append(mounts, corev1ac.VolumeMount().WithName(scratchVolumeName).WithMountPath(scratch))
	}
	mounts = append(mounts, corev1ac.VolumeMount().WithName(tmpVolumeName).WithMountPath(tmpDir))
	if m := rt.loggingMount(); m != nil {
		mounts = append(mounts, m)
	}
	args, metricsPort := rt.metrics(args)
	rr := engineResources(dc, memoryLimitOr(rt.UsenetMemoryLimit, DefaultUsenetMemoryLimit))
	return corev1ac.Container().
		WithName(engineContainerName).
		WithImage(image).
		WithCommand(cmd...).
		WithArgs(args...).
		WithPorts(metricsPort).
		WithEnv(append(engineEnv(rt), corev1ac.EnvVar().WithName("NODE_NAME").WithValueFrom(corev1ac.EnvVarSource().
			WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("spec.nodeName"))))...).
		WithResources(resourceRequirementsAC(rr)).
		WithSecurityContext(containerSecurityContextAC()).
		WithVolumeMounts(mounts...)
}

// directContainer builds the direct engine's container. Its argv is
// [EngineCommand]'s. It opens no port but metrics: every connection it
// makes is outbound.
func directContainer(dc *downloadv1alpha1.DownloadClient, image, dataDir, scratchDir string, rt EngineRuntime) *corev1ac.ContainerApplyConfiguration {
	scratch, _ := engineDirs(dc, scratchDir)
	cmd, args := EngineCommand(dc, dataDir, scratchDir)
	mounts := []*corev1ac.VolumeMountApplyConfiguration{
		corev1ac.VolumeMount().WithName(dataVolumeName).WithMountPath(dataDir),
	}
	if scratchVolume(dc) != nil {
		mounts = append(mounts, corev1ac.VolumeMount().WithName(scratchVolumeName).WithMountPath(scratch))
	}
	mounts = append(mounts, corev1ac.VolumeMount().WithName(tmpVolumeName).WithMountPath(tmpDir))
	if m := rt.loggingMount(); m != nil {
		mounts = append(mounts, m)
	}
	args, metricsPort := rt.metrics(args)
	rr := engineResources(dc, memoryLimitOr(rt.DirectMemoryLimit, DefaultDirectMemoryLimit))
	return corev1ac.Container().
		WithName(engineContainerName).
		WithImage(image).
		WithCommand(cmd...).
		WithArgs(args...).
		WithPorts(metricsPort).
		WithEnv(append(engineEnv(rt), corev1ac.EnvVar().WithName("NODE_NAME").WithValueFrom(corev1ac.EnvVarSource().
			WithFieldRef(corev1ac.ObjectFieldSelector().WithFieldPath("spec.nodeName"))))...).
		WithResources(resourceRequirementsAC(rr)).
		WithSecurityContext(containerSecurityContextAC()).
		WithVolumeMounts(mounts...)
}

// engineDirs resolves the usenet or direct engine's working and publish
// directories: its scratch.path when set, else the scratch mount the
// controller was started with; and its publishDir, "" meaning the data mount.
func engineDirs(dc *downloadv1alpha1.DownloadClient, scratchDir string) (scratch, publish string) {
	scratch = scratchDir
	if dc.Spec.Usenet != nil {
		if dc.Spec.Usenet.Scratch != nil && dc.Spec.Usenet.Scratch.Path != "" {
			scratch = dc.Spec.Usenet.Scratch.Path
			if usenetFleet(dc) {
				// A directory an engine on the shared volume: the kubelet
				// expands $(POD_NAME) from the container's environment, so
				// an engine re-attaches its own transfers and no other's.
				scratch = filepath.Join(scratch, "$(POD_NAME)")
			}
		}
		publish = dc.Spec.Usenet.PublishDir
	}
	if d := dc.Spec.Direct; d != nil {
		if d.Scratch != nil && d.Scratch.Path != "" {
			scratch = d.Scratch.Path
		}
		publish = d.PublishDir
	}
	return scratch, publish
}

// validateEngineDirs refuses a scratch path or publish dir that is not under
// the data mount: the engine mounts nothing else there, so a directory
// outside it would land on the read-only root filesystem, and the importer
// could not see the result. CEL cannot check this, since the mount point is
// a controller flag, not a spec value.
func validateEngineDirs(dc *downloadv1alpha1.DownloadClient, dataDir string) error {
	check := func(field, dir string) error {
		if dir == "" {
			return nil
		}
		if !underDir(dataDir, dir) {
			return fmt.Errorf("downloadclient: %s %q is not under the data mount %q", field, dir, dataDir)
		}
		return nil
	}
	if t := dc.Spec.Torrent; t != nil {
		if t.Scratch != nil {
			if err := check("spec.torrent.scratch.path", t.Scratch.Path); err != nil {
				return err
			}
		}
		return check("spec.torrent.publishDir", t.PublishDir)
	}
	if d := dc.Spec.Direct; d != nil {
		if d.Scratch != nil {
			if err := check("spec.direct.scratch.path", d.Scratch.Path); err != nil {
				return err
			}
		}
		return check("spec.direct.publishDir", d.PublishDir)
	}
	if dc.Spec.Usenet == nil {
		return nil
	}
	if dc.Spec.Usenet.Scratch != nil {
		if err := check("spec.usenet.scratch.path", dc.Spec.Usenet.Scratch.Path); err != nil {
			return err
		}
	}
	return check("spec.usenet.publishDir", dc.Spec.Usenet.PublishDir)
}

// underDir reports whether dir is root itself or a descendant of it, on
// cleaned paths, so "/data2" is not under "/data".
func underDir(root, dir string) bool {
	root, dir = filepath.Clean(root), filepath.Clean(dir)
	return dir == root || strings.HasPrefix(dir, root+string(filepath.Separator))
}

// scratchSize is UsenetSpec.Scratch.SizeLimit when set, else
// [defaultScratchSize] -- restated for the same in-memory-object reason
// [torrentReplicas] restates the replicas floor.
func scratchSize(dc *downloadv1alpha1.DownloadClient) resource.Quantity {
	if sc := scratchSpec(dc); sc != nil && !sc.SizeLimit.IsZero() {
		return sc.SizeLimit
	}
	return resource.MustParse(defaultScratchSize)
}

// scratchSpec is the client's working-area placement: spec.usenet.scratch,
// spec.torrent.scratch or spec.direct.scratch. For a torrent client nil
// means no working area at all (a torrent downloads in publishDir); for
// usenet and direct nil still means an emptyDir ([scratchVolume]).
func scratchSpec(dc *downloadv1alpha1.DownloadClient) *downloadv1alpha1.ScratchSpec {
	switch {
	case dc.Spec.Usenet != nil:
		return dc.Spec.Usenet.Scratch
	case dc.Spec.Torrent != nil:
		return dc.Spec.Torrent.Scratch
	case dc.Spec.Direct != nil:
		return dc.Spec.Direct.Scratch
	}
	return nil
}

// scratchPerReplica reports whether a torrent client's working area is a
// claim per replica (volumeClaimTemplates): a storage class with no volume
// to bind. One ReadWriteOnce claim shared by several StatefulSet pods would
// leave all but one unschedulable.
func scratchPerReplica(dc *downloadv1alpha1.DownloadClient) bool {
	sc := scratchSpec(dc)
	return (dc.Spec.Torrent != nil || usenetFleet(dc)) && sc != nil && sc.Path == "" && sc.ExistingClaim == "" &&
		sc.StorageClassName != nil && sc.VolumeName == ""
}

// scratchVolume returns the usenet pod's scratch volume: a PersistentVolumeClaim
// when UsenetSpec.Scratch.StorageClassName is set (the caller is responsible
// for having applied that claim -- see buildScratchPVC), or an emptyDir sized
// from scratchSize otherwise. ScratchSpec's own doc comment is explicit that
// "nil = emptyDir backed by node storage", so this branches on nil-ness, not
// on any other signal.
func scratchVolume(dc *downloadv1alpha1.DownloadClient) *corev1ac.VolumeApplyConfiguration {
	sc := scratchSpec(dc)
	if (dc.Spec.Torrent != nil && sc == nil) || scratchPerReplica(dc) {
		// No working area, or one the StatefulSet's claim template supplies.
		return nil
	}
	switch {
	case sc != nil && sc.Path != "":
		// The working area is a directory on the data mount: no volume.
		return nil
	case sc != nil && sc.ExistingClaim != "":
		return corev1ac.Volume().WithName(scratchVolumeName).WithPersistentVolumeClaim(
			corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(sc.ExistingClaim))
	case needsScratchClaim(dc):
		return corev1ac.Volume().WithName(scratchVolumeName).WithPersistentVolumeClaim(
			corev1ac.PersistentVolumeClaimVolumeSource().WithClaimName(scratchClaimName(dc.Name)))
	}
	size := scratchSize(dc)
	return corev1ac.Volume().WithName(scratchVolumeName).WithEmptyDir(
		corev1ac.EmptyDirVolumeSource().WithSizeLimit(size))
}

// needsScratchClaim reports whether the controller makes the scratch claim
// itself: a storageClassName asks a provisioner for one, a volumeName binds
// one to an existing PersistentVolume.
func needsScratchClaim(dc *downloadv1alpha1.DownloadClient) bool {
	sc := scratchSpec(dc)
	if sc == nil || scratchPerReplica(dc) {
		return false
	}
	return sc.Path == "" && sc.ExistingClaim == "" && (sc.StorageClassName != nil || sc.VolumeName != "")
}

// buildScratchPVC renders the companion PersistentVolumeClaim a usenet client
// needs when it names a StorageClass. It is applied (via [k8s.Apply]) before
// the Deployment that references it, same as [buildStatefulSet] needs no PVC
// at all because torrent engines write straight into the shared /data volume.
func buildScratchPVC(dc *downloadv1alpha1.DownloadClient, owner *metav1ac.OwnerReferenceApplyConfiguration) *corev1ac.PersistentVolumeClaimApplyConfiguration {
	size := scratchSize(dc)
	modes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
	sc := scratchSpec(dc)
	if sc != nil && len(sc.AccessModes) > 0 {
		modes = sc.AccessModes
	}
	spec := corev1ac.PersistentVolumeClaimSpec().
		WithAccessModes(modes...).
		WithResources(corev1ac.VolumeResourceRequirements().WithRequests(corev1.ResourceList{
			corev1.ResourceStorage: size,
		}))
	switch {
	case sc != nil && sc.StorageClassName != nil:
		spec = spec.WithStorageClassName(*sc.StorageClassName)
	case sc != nil && sc.VolumeName != "":
		// Static binding: an empty class keeps every dynamic provisioner
		// out, so only the named PersistentVolume can satisfy the claim.
		spec = spec.WithStorageClassName("")
	}
	if sc != nil && sc.VolumeName != "" {
		spec = spec.WithVolumeName(sc.VolumeName)
	}
	return corev1ac.PersistentVolumeClaim(scratchClaimName(dc.Name), dc.Namespace).
		WithLabels(selectorLabels(dc)).
		WithOwnerReferences(owner).
		WithSpec(spec)
}

// buildStatefulSet renders the torrent engine's StatefulSet: spec.replicas
// ordinals (floored at 1), each mounting the shared /data volume, running
// [torrentContainer]. It carries no volumeClaimTemplates -- spec §6.3's torrent
// engine pod persists its re-attach state under /data/torrents/.state on the
// shared volume, not on a per-ordinal PVC, so the StatefulSet's only reason to
// exist is the stable "<workload>-<ordinal>" pod identity re-attach depends
// on, not per-pod storage.
//
// spec.torrent.scratch adds the working area: a claim per ordinal through
// volumeClaimTemplates for a storage class ([scratchPerReplica]), else the
// volume [scratchVolume] renders.
func buildStatefulSet(dc *downloadv1alpha1.DownloadClient, name, image, dataDir, scratchDir, dataClaimName string, rt EngineRuntime, secrets map[string]string, owner *metav1ac.OwnerReferenceApplyConfiguration) *appsv1ac.StatefulSetApplyConfiguration {
	return buildEngineStatefulSet(dc, torrentReplicas(dc), name, image, dataDir, scratchDir, dataClaimName, rt, secrets, owner)
}

// buildEngineStatefulSet renders any protocol's StatefulSet at replicas.
//
// A direct engine is a StatefulSet of one for the same identity: its
// durable and its working area are ordinal 0's.
//
// A usenet engine is a StatefulSet for what a torrent engine is one (spec
// 2026-11-27 §6.1): the ordinal is the engine's identity, its durable's and
// its working area's, so a pod that comes back finds its unacked commands
// and its manifests, and no other pod can. Its pods start and stop
// together (Parallel: nothing orders them), one a node (a required
// anti-affinity: two engines on one link would share what the bandwidth
// budget gives each), and a roll deletes a pod before it makes the next,
// so two engines never run under one identity.
func buildEngineStatefulSet(dc *downloadv1alpha1.DownloadClient, replicas int32, name, image, dataDir, scratchDir, dataClaimName string, rt EngineRuntime, secrets map[string]string, owner *metav1ac.OwnerReferenceApplyConfiguration) *appsv1ac.StatefulSetApplyConfiguration {
	labels := selectorLabels(dc)
	var container *corev1ac.ContainerApplyConfiguration
	switch {
	case dc.Spec.Usenet != nil:
		container = usenetContainer(dc, image, dataDir, scratchDir, rt)
	case dc.Spec.Direct != nil:
		container = directContainer(dc, image, dataDir, scratchDir, rt)
	default:
		container = torrentContainer(dc, image, dataDir, scratchDir, rt)
	}
	pod := podSpecAC(dc, container, dataClaimName, rt, scratchVolume(dc))
	spec := appsv1ac.StatefulSetSpec().
		WithReplicas(replicas).
		WithSelector(metav1ac.LabelSelector().WithMatchLabels(labels))
	if dc.Spec.Usenet != nil {
		if pod.Affinity == nil {
			pod.WithAffinity(corev1ac.Affinity())
		}
		pod.Affinity.WithPodAntiAffinity(corev1ac.PodAntiAffinity().
			WithRequiredDuringSchedulingIgnoredDuringExecution(corev1ac.PodAffinityTerm().
				WithTopologyKey(corev1.LabelHostname).
				WithLabelSelector(metav1ac.LabelSelector().WithMatchLabels(labels))))
		spec = spec.WithPodManagementPolicy(appsv1.ParallelPodManagement)
	}
	spec = spec.WithTemplate(podTemplateAC(engineConfigHash(dc, secrets), image, labels, pod))
	if scratchPerReplica(dc) {
		sc := scratchSpec(dc)
		modes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		if len(sc.AccessModes) > 0 {
			modes = sc.AccessModes
		}
		spec = spec.WithVolumeClaimTemplates(corev1ac.PersistentVolumeClaim(scratchVolumeName, "").
			WithLabels(labels).
			WithSpec(corev1ac.PersistentVolumeClaimSpec().
				WithStorageClassName(*sc.StorageClassName).
				WithAccessModes(modes...).
				WithResources(corev1ac.VolumeResourceRequirements().WithRequests(corev1.ResourceList{
					corev1.ResourceStorage: scratchSize(dc),
				}))))
	}

	return appsv1ac.StatefulSet(name, dc.Namespace).
		WithLabels(labels).
		WithOwnerReferences(owner).
		WithSpec(spec)
}

// claimTemplatesChanged reports whether the StatefulSet desired would change
// live's volumeClaimTemplates, which the apiserver refuses to update in
// place: the scratch claim's presence, class, access modes or size.
func claimTemplatesChanged(live *appsv1.StatefulSet, desired *appsv1ac.StatefulSetApplyConfiguration) bool {
	want := desired.Spec.VolumeClaimTemplates
	have := live.Spec.VolumeClaimTemplates
	if len(want) != len(have) {
		return true
	}
	for i := range want {
		w, h := want[i], have[i]
		if *w.Name != h.Name || !equalStringPtr(w.Spec.StorageClassName, h.Spec.StorageClassName) ||
			!slices.Equal(w.Spec.AccessModes, h.Spec.AccessModes) {
			return true
		}
		ws, hs := (*w.Spec.Resources.Requests)[corev1.ResourceStorage], h.Spec.Resources.Requests[corev1.ResourceStorage]
		if ws.Cmp(hs) != 0 {
			return true
		}
	}
	return false
}

func equalStringPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
