{{/*
Name helpers -- standard Helm shapes.
*/}}
{{- define "clustarr.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "clustarr.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "clustarr.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
The Secret holding the Torznab facade's API keys (--facade-api-key-secret on
the manager and the index agent, which must name the same Secret). The
manager creates it with one random key when it is absent and never modifies
it; the index agent only reads it. The chart only names it -- it does not
render it -- so `helm uninstall` leaves the key behind for a reinstall to
reuse. Set agents.index.facade.apiKeySecret to use a Secret you manage.
*/}}
{{- define "clustarr.facadeAPIKeySecret" -}}
{{- default (printf "%s-index-facade" (include "clustarr.fullname" .)) .Values.agents.index.facade.apiKeySecret -}}
{{- end -}}

{{- define "clustarr.labels" -}}
helm.sh/chart: {{ include "clustarr.chart" . }}
app.kubernetes.io/name: {{ include "clustarr.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: clustarr
{{- /* The build the pods run (the clustarr image's tag, appVersion when
       unset), which a log store reads as the version; markers.yaml
       overrides it with the native image's. */}}
{{- with default .Chart.AppVersion .Values.image.clustarr.tag }}
app.kubernetes.io/version: {{ . | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
The logging ConfigMap's volume and mount (structured-logging design §6):
every pod mounts <release>-logging read-only at /etc/clustarr, as a
directory and never a subPath, which would never receive an update.
*/}}
{{- define "clustarr.loggingVolume" -}}
- name: logging
  configMap:
    name: {{ include "clustarr.fullname" . }}-logging
{{- end -}}
{{- define "clustarr.loggingMount" -}}
- name: logging
  mountPath: /etc/clustarr
  readOnly: true
{{- end -}}

{{/*
Selector labels for one component. Call with (dict "root" $ "component" "manager").
Immutable on a Deployment, so keep this to name/instance/component only --
adding the chart version here would break every upgrade.
*/}}
{{/*
clustarr.managerPorts is the manager container's ports besides metrics and
health, as a JSON list: the External Metrics API's and the data service's
(ADR-0028). The Live TV tuner's port is the executor's (templates/livetv.yaml;
ADR-0025 part 8).
*/}}
{{- define "clustarr.managerPorts" -}}
{{- $ports := list }}
{{- if .Values.autoscaling.enabled }}
{{- $ports = append $ports (dict "name" "extmetrics" "containerPort" 6443) }}
{{- end }}
{{- if .Values.manager.data.enabled }}
{{- $ports = append $ports (dict "name" "data" "containerPort" (int .Values.manager.data.port)) }}
{{- end }}
{{- toJson $ports }}
{{- end }}

{{- define "clustarr.selectorLabels" -}}
app.kubernetes.io/name: {{ include "clustarr.name" .root }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/*
Image reference. Call with (dict "root" $ "which" "clustarr"|"native"), the
key under .Values.image.
*/}}
{{- define "clustarr.image" -}}
{{- $img := index .root.Values.image .which -}}
{{- $tag := default .root.Chart.AppVersion $img.tag -}}
{{- if .root.Values.image.registry -}}
{{- printf "%s/%s:%s" .root.Values.image.registry $img.repository $tag -}}
{{- else -}}
{{- printf "%s:%s" $img.repository $tag -}}
{{- end -}}
{{- end -}}

{{/*
NATS client URL: an explicit natsUrl wins, otherwise the bundled subchart's
service (the nats chart names its client service after the release).
*/}}
{{- define "clustarr.natsUrl" -}}
{{- if .Values.natsUrl -}}
{{- .Values.natsUrl -}}
{{- else -}}
{{- printf "nats://%s-nats.%s.svc:4222" .Release.Name .Release.Namespace -}}
{{- end -}}
{{- end -}}

{{/*
The S3 the object stores keep their bytes in (ADR-0029): an explicit
objectStorage.endpoint wins, otherwise the bundled seaweedfs subchart's S3
Service (its fullname, <release>-seaweedfs, then -s3) on the filers' port.
*/}}
{{- define "clustarr.s3Endpoint" -}}
{{- if .Values.objectStorage.endpoint -}}
{{- .Values.objectStorage.endpoint -}}
{{- else if .Values.seaweedfs.enabled -}}
{{- printf "http://%s-seaweedfs-s3.%s.svc:%v" .Release.Name .Release.Namespace (dig "filer" "s3" "port" 8333 .Values.seaweedfs) -}}
{{- else -}}
{{- fail "objectStorage.endpoint is required when seaweedfs.enabled is false: the object stores keep their bytes in S3 (ADR-0029)" -}}
{{- end -}}
{{- end -}}

{{/*
The Secret holding the S3 key pair: objectStorage.existingSecret, else the
one the seaweedfs subchart generates and keeps.
*/}}
{{- define "clustarr.s3Secret" -}}
{{- if .Values.objectStorage.existingSecret -}}
{{- .Values.objectStorage.existingSecret -}}
{{- else if .Values.seaweedfs.enabled -}}
{{- printf "%s-seaweedfs-s3-secret" .Release.Name -}}
{{- end -}}
{{- end -}}

{{/*
clustarr.s3Env is the CLUSTARR_S3_* environment of every process that binds
an object store (pkg/events/s3blobs). Call with (dict "root" $ "readOnly"
bool): a reader alone (the ui) signs with objectStorage.readOnly's keys --
with the bundled subchart its Read and List identity -- every writer with
the admin keys.
*/}}
{{- define "clustarr.s3Env" -}}
{{- $root := .root -}}
{{- $o := $root.Values.objectStorage -}}
{{- $idKey := $o.accessKeyIDKey -}}
{{- $secretKey := $o.secretAccessKeyKey -}}
{{- if .readOnly -}}
{{- $idKey = $o.readOnly.accessKeyIDKey -}}
{{- $secretKey = $o.readOnly.secretAccessKeyKey -}}
{{- end -}}
- name: CLUSTARR_S3_ENDPOINT
  value: {{ include "clustarr.s3Endpoint" $root | quote }}
{{- with include "clustarr.s3Secret" $root }}
- name: CLUSTARR_S3_ACCESS_KEY_ID
  valueFrom:
    secretKeyRef:
      name: {{ . }}
      key: {{ $idKey }}
- name: CLUSTARR_S3_SECRET_ACCESS_KEY
  valueFrom:
    secretKeyRef:
      name: {{ . }}
      key: {{ $secretKey }}
{{- end }}
{{- with $o.region }}
- name: CLUSTARR_S3_REGION
  value: {{ . | quote }}
{{- end }}
{{- if and .publicURL $o.publicURL }}
- name: CLUSTARR_S3_PUBLIC_URL
  value: {{ $o.publicURL | quote }}
{{- end }}
{{- end -}}

{{/*
Whether the JetStream topology must be collapsed to one replica (R1 streams
and KV buckets). An explicit natsSingleNode wins; otherwise it is derived from
the bundled subchart, because R3 streams cannot be created on a NATS that is
not clustered three ways and every service would fail to start (§12).
*/}}
{{- define "clustarr.natsSingleNode" -}}
{{- if kindIs "bool" .Values.natsSingleNode -}}
{{- .Values.natsSingleNode -}}
{{- else if not .Values.nats.enabled -}}
false
{{- else if not (dig "config" "cluster" "enabled" false .Values.nats) -}}
true
{{- else if lt (int (dig "config" "cluster" "replicas" 3 .Values.nats)) 3 -}}
true
{{- else -}}
false
{{- end -}}
{{- end -}}

{{/*
CLUSTARR_CONSUMER_SLOTS from a consumerSlots map (consumer -> per-pod
slots): "a=1,b=2", keys in sorted order (spec 2026-10-06 §9.2). The
autoscale reconciler reads the same value from the pod template.
*/}}
{{- define "clustarr.consumerSlots" -}}
{{- $pairs := list -}}
{{- range $consumer, $slots := . -}}
{{- $pairs = append $pairs (printf "%s=%d" $consumer (int $slots)) -}}
{{- end -}}
{{- join "," $pairs -}}
{{- end -}}

{{/*
Guard rails. These are correctness invariants from the design spec, not
preferences, so they fail the render rather than warn.
*/}}
{{/*
clustarr.everyTermHas is "true" when affinity has a required node-affinity
term and every term holds every one of exprs: the check for a placement a
subchart takes literally (control-plane placement design §5.2, §5.5).
Call with (dict "affinity" <affinity map> "exprs" <list of expressions>).
*/}}
{{- define "clustarr.everyTermHas" -}}
{{- $terms := list -}}
{{- with .affinity -}}{{- with .nodeAffinity -}}{{- with .requiredDuringSchedulingIgnoredDuringExecution -}}
{{- $terms = .nodeSelectorTerms | default list -}}
{{- end -}}{{- end -}}{{- end -}}
{{- $ok := gt (len $terms) 0 -}}
{{- range $term := $terms -}}
{{- range $want := $.exprs -}}
{{- $found := false -}}
{{- range $have := ($term.matchExpressions | default list) -}}
{{- if and (eq $have.key $want.key) (eq $have.operator $want.operator) (eq (toJson ($have.values | default list)) (toJson ($want.values | default list))) -}}
{{- $found = true -}}
{{- end -}}
{{- end -}}
{{- if not $found -}}{{- $ok = false -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- if $ok }}true{{ end -}}
{{- end -}}

{{/*
clustarr.plexDatabaseDeclared is "true" when Plex's database is declared to
CloudNativePG by the manager (cluster-plex.postgres.cnpg.enabled, ADR-0033:
the one switch this chart and cluster-plex's both read), and empty when
this chart renders the Cluster (templates/plex-db.yaml).
*/}}
{{- define "clustarr.plexDatabaseDeclared" -}}
{{- if dig "postgres" "cnpg" "enabled" false (index .Values "cluster-plex") }}true{{ end -}}
{{- end -}}

{{- define "clustarr.validate" -}}
{{- /* A Cluster this chart renders needs the operator's webhook up first.
       One the manager declares does not: the declaration is offered
       again until the operator takes it (ADR-0033), so a first install
       that brings the operator is one step. */}}
{{- $rendersCluster := or (and (or .Values.postgres.enabled .Values.library.cluster) (not .Values.postgres.cnpg.enabled)) (and (index .Values "cluster-plex" "enabled") (not (include "clustarr.plexDatabaseDeclared" .))) -}}
{{- if and .Values.postgres.cnpg.enabled (not (or .Values.postgres.enabled .Values.library.cluster)) -}}
{{- fail "postgres.cnpg.enabled has the manager declare the Cluster this chart would render, and with library.cluster=false and postgres.enabled=false there is none: set library.cluster=true, or leave postgres.cnpg.enabled off for a Postgres this chart does not run." -}}
{{- end -}}
{{- if and .Values.postgres.cnpg.certManager.enabled (not .Values.postgres.cnpg.enabled) -}}
{{- fail "postgres.cnpg.certManager.enabled has cert-manager issue the certificates of the Cluster the manager declares, and with postgres.cnpg.enabled=false the manager declares none: set postgres.cnpg.enabled=true. This chart renders no Certificate itself; for a Cluster it renders, name Secrets of your own in postgres.cluster." -}}
{{- end -}}
{{- if and .Values.postgres.cnpg.externalSecrets.enabled (not .Values.postgres.cnpg.enabled) -}}
{{- fail "postgres.cnpg.externalSecrets.enabled has External Secrets make the password Secrets of the database the manager declares, and with postgres.cnpg.enabled=false the manager declares none: set postgres.cnpg.enabled=true. This chart renders no ExternalSecret itself." -}}
{{- end -}}
{{- if and $rendersCluster (index .Values "cloudnative-pg" "enabled") .Release.IsInstall -}}
{{- fail "library.cluster (the library store's CloudNativePG Cluster, on by default), postgres.enabled or cluster-plex.enabled cannot be set with cloudnative-pg.enabled on a first `helm install`: CNPG's admission webhook fails closed until the operator this chart would install is Ready. Install the operator first (cloudnative-pg.enabled=true with library.cluster=false, --wait), then upgrade with library.cluster=true. With CloudNativePG already running in the cluster, leave cloudnative-pg.enabled=false and there is nothing to order. Or set postgres.cnpg.enabled=true (and cluster-plex.postgres.cnpg.enabled=true with cluster-plex): the databases are then declared by the manager once the operator answers, in one install." -}}
{{- end -}}
{{- if and .Values.postgres.enabled (not .Values.postgres.cnpg.enabled) (index .Values "cloudnative-pg" "enabled") .Release.IsInstall -}}
{{- fail "postgres.enabled and cloudnative-pg.enabled cannot both be true on a first `helm install`: CNPG's admission webhook fails closed until the operator this chart would install is actually Ready, and a first install submits every rendered object -- including the Cluster -- in one pass, before that operator can possibly be running yet. Install in two steps instead: `helm install ... --set cloudnative-pg.enabled=true --set postgres.enabled=false --wait` (waits for the bundled operator's own resources to be Ready), then `helm upgrade ... --set cloudnative-pg.enabled=true --set postgres.enabled=true` to add the Cluster once its webhook is up. If CloudNativePG is already running elsewhere in the cluster, leave cloudnative-pg.enabled=false and set only postgres.enabled=true -- there is no ordering problem to guard against then, just `kubectl wait --for=condition=Available deployment/cnpg-controller-manager -n cnpg-system` first." -}}
{{- end -}}
{{- if and (not .Values.storage.data.existingClaim) (ne .Values.storage.data.accessMode "ReadWriteMany") -}}
{{- fail "storage.data.accessMode must be ReadWriteMany: /data is one volume shared by the manager, the import and caption agents, markers, the download engines and the transcode pools, and import is a hardlink or rename inside that single filesystem. Use CephFS, or NFS/Longhorn RWX. Never exFAT or SMB -- neither can represent the hardlinks and atomic renames the importer depends on." -}}
{{- end -}}
{{- with .Values.manager.cardigann.definitions -}}
{{- if and .configMap .existingClaim -}}
{{- fail "manager.cardigann.definitions: set configMap or existingClaim, not both: the manager's bundle loader reads one Cardigann definitions directory (--cardigann-definitions-dir), mounted from exactly one volume." -}}
{{- end -}}
{{- end -}}
{{- if and .Values.ui.enabled .Values.ui.autoscaling.enabled -}}
{{- $a := .Values.ui.autoscaling -}}
{{- if hasKey .Values.ui "replicas" -}}
{{- fail "ui.replicas and ui.autoscaling.enabled cannot both be set: the HorizontalPodAutoscaler owns the count between ui.autoscaling.minReplicas and maxReplicas, and the Deployment carries no spec.replicas." -}}
{{- end -}}
{{- if lt (int $a.minReplicas) 1 -}}
{{- fail "ui.autoscaling.minReplicas must be at least 1: a ui with no pod answers nothing, and the HPA scales on the pods' CPU." -}}
{{- end -}}
{{- if gt (int $a.minReplicas) (int $a.maxReplicas) -}}
{{- fail (printf "ui.autoscaling.minReplicas (%v) exceeds maxReplicas (%v)" $a.minReplicas $a.maxReplicas) -}}
{{- end -}}
{{- $p := include "clustarr.placementProfile" (dict "root" $ "values" .Values.ui) | fromJson -}}
{{- if and $p.onePerNode (gt (int $a.maxReplicas) (int $p.replicas)) -}}
{{- fail (printf "ui.autoscaling.maxReplicas (%v) exceeds placement profile %q's %v: the profile runs one pod per node, so a replica past its count would stay Pending for good" $a.maxReplicas .Values.ui.placement $p.replicas) -}}
{{- end -}}
{{- if not (dig "requests" "cpu" "" .Values.ui.resources) -}}
{{- fail "ui.autoscaling.enabled needs ui.resources.requests.cpu: the HPA targets CPU utilization, which is a share of the request." -}}
{{- end -}}
{{- end -}}
{{- if and .Values.ui.enabled .Values.ui.httpRoute.enabled (not .Values.ui.httpRoute.parentRefs) -}}
{{- fail "ui.httpRoute.enabled needs ui.httpRoute.parentRefs: the Gateway (name, namespace, and sectionName for one listener) the route attaches to; a route with no parent is attached to nothing." -}}
{{- end -}}
{{- if .Values.placement.enabled -}}
{{- $cp := .Values.placement.profiles.controlPlane.nodeAffinity -}}
{{- $workers := .Values.placement.profiles.workers.nodeAffinity -}}
{{- $nats := .Values.nats | default dict -}}
{{- if and $nats.enabled (dig "config" "cluster" "enabled" false $nats) -}}
{{- if ne (include "clustarr.everyTermHas" (dict "affinity" (dig "podTemplate" "merge" "spec" "affinity" dict $nats) "exprs" $cp)) "true" -}}
{{- fail "placement.enabled: nats.podTemplate.merge.spec.affinity must hold placement.profiles.controlPlane's nodeAffinity in every required term: the NATS servers run one per control-plane node (control-plane placement design §5.2), and the nats subchart takes its placement literally." -}}
{{- end -}}
{{- end -}}
{{- if and $nats.enabled (dig "natsBox" "enabled" true $nats) -}}
{{- if ne (include "clustarr.everyTermHas" (dict "affinity" (dig "natsBox" "podTemplate" "merge" "spec" "affinity" dict $nats) "exprs" $workers)) "true" -}}
{{- fail "placement.enabled: nats.natsBox.podTemplate.merge.spec.affinity must hold placement.profiles.workers' nodeAffinity in every required term: nats-box runs on the workers with everything else (control-plane placement design §5.5)." -}}
{{- end -}}
{{- end -}}
{{- if and (index .Values "cluster-plex" "enabled") (dig "proxy" "enabled" false (index .Values "cluster-plex")) -}}
{{- if ne (include "clustarr.everyTermHas" (dict "affinity" (dig "proxy" "affinity" dict (index .Values "cluster-plex")) "exprs" $cp)) "true" -}}
{{- fail "placement.enabled: cluster-plex.proxy.affinity must hold placement.profiles.controlPlane's nodeAffinity in every required term: the proxy has its own LoadBalancer Service, and a workload behind a LoadBalancer Service runs on the control plane, where the BGP peers are (owner, 2026-10-21; control-plane placement design §5.5)." -}}
{{- end -}}
{{- end -}}
{{- if index .Values "cluster-plex" "enabled" -}}
{{- if ne (include "clustarr.everyTermHas" (dict "affinity" (dig "plex" "affinity" dict (index .Values "cluster-plex")) "exprs" $cp)) "true" -}}
{{- fail "placement.enabled: cluster-plex.plex.affinity must hold placement.profiles.controlPlane's nodeAffinity in every required term: a workload behind a LoadBalancer Service runs on the control plane, where the BGP peers are (owner, 2026-10-21; control-plane placement design §5.5)." -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Placement (docs/superpowers/specs/2026-10-21-control-plane-placement-design.md
§3). clustarr.placementProfile is the profile a component's values name, as
JSON: {} with placement off or when the component names none.
Call with (dict "root" $ "values" <component values>).
*/}}
{{- define "clustarr.placementProfile" -}}
{{- $p := dict -}}
{{- if .root.Values.placement.enabled -}}
{{- with .values.placement -}}
{{- $p = index $.root.Values.placement.profiles . | default dict -}}
{{- if not $p -}}
{{- fail (printf "placement %q names no profile under placement.profiles" .) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $p -}}
{{- end -}}

{{/*
clustarr.placement renders a pod's nodeSelector, tolerations and affinity:
the component's own, with the profile's expressions joined to every required
node-affinity term (terms OR, so a new term would let the pod skip them),
the profile's tolerations added, and, for a onePerNode profile, a required
pod anti-affinity on kubernetes.io/hostname over the component's own pods.
With placement off it is exactly the component's own three keys.
Call with (dict "root" $ "values" <component values> "component" <name>),
included at the pod spec's indentation with nindent.
*/}}
{{- define "clustarr.placement" -}}
{{- $p := include "clustarr.placementProfile" . | fromJson -}}
{{- $affinity := deepCopy (.values.affinity | default dict) -}}
{{- if $p.nodeAffinity -}}
{{- $na := $affinity.nodeAffinity | default dict -}}
{{- $req := $na.requiredDuringSchedulingIgnoredDuringExecution | default dict -}}
{{- $terms := list -}}
{{- range ($req.nodeSelectorTerms | default (list (dict))) -}}
{{- $t := deepCopy . -}}
{{- $_ := set $t "matchExpressions" (concat (.matchExpressions | default list) $p.nodeAffinity) -}}
{{- $terms = append $terms $t -}}
{{- end -}}
{{- $_ := set $req "nodeSelectorTerms" $terms -}}
{{- $_ := set $na "requiredDuringSchedulingIgnoredDuringExecution" $req -}}
{{- $_ := set $affinity "nodeAffinity" $na -}}
{{- end -}}
{{- if $p.onePerNode -}}
{{- $paa := $affinity.podAntiAffinity | default dict -}}
{{- $sel := include "clustarr.selectorLabels" (dict "root" .root "component" .component) | fromYaml -}}
{{- $anti := append ($paa.requiredDuringSchedulingIgnoredDuringExecution | default list) (dict "topologyKey" "kubernetes.io/hostname" "labelSelector" (dict "matchLabels" $sel)) -}}
{{- $_ := set $paa "requiredDuringSchedulingIgnoredDuringExecution" $anti -}}
{{- $_ := set $affinity "podAntiAffinity" $paa -}}
{{- end -}}
{{- $tolerations := concat (.values.tolerations | default list) ($p.tolerations | default list) -}}
{{- with .values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with $tolerations }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with $affinity }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end -}}

{{/*
clustarr.placementReplicas is a Deployment's replicas: the component's own
when set, else a onePerNode profile's, else .default. More than a onePerNode
profile allows fails the render: the extra pod would stay Pending for good.
Call with (dict "root" $ "values" <component values> "component" <values key> "default" <int>).
*/}}
{{- define "clustarr.placementReplicas" -}}
{{- $p := include "clustarr.placementProfile" . | fromJson -}}
{{- $n := .default -}}
{{- if $p.onePerNode -}}{{- $n = $p.replicas -}}{{- end -}}
{{- if hasKey .values "replicas" -}}
{{- if and $p.onePerNode (gt (int .values.replicas) (int $p.replicas)) -}}
{{- fail (printf "%s.replicas (%v) exceeds placement profile %q's %v: the profile runs one pod per node" .component .values.replicas .values.placement $p.replicas) -}}
{{- end -}}
{{- $n = .values.replicas -}}
{{- end -}}
{{- int $n -}}
{{- end -}}

{{/*
clustarr.onePerNode is "true" for a component whose profile runs one pod per
node, else "": its Deployment rolls with maxSurge 0, since with exactly one
eligible node per pod a surge pod has nowhere to go.
Call with (dict "root" $ "values" <component values>).
*/}}
{{- define "clustarr.onePerNode" -}}
{{- $p := include "clustarr.placementProfile" . | fromJson -}}
{{- if $p.onePerNode }}true{{ end -}}
{{- end -}}

{{/*
clustarr.cnpgAffinity is a CloudNativePG Cluster's spec.affinity from its
placement profile: the profile's expressions as a required node affinity, its
tolerations, and for a onePerNode profile a required anti-affinity on
kubernetes.io/hostname. Empty with placement off.
Call with (dict "root" $ "values" <the Cluster's values>).
*/}}
{{- define "clustarr.cnpgAffinity" -}}
{{- $p := include "clustarr.placementProfile" . | fromJson -}}
{{- $a := dict -}}
{{- if $p.nodeAffinity -}}
{{- if $p.onePerNode -}}
{{- $_ := set $a "enablePodAntiAffinity" true -}}
{{- $_ := set $a "podAntiAffinityType" "required" -}}
{{- $_ := set $a "topologyKey" "kubernetes.io/hostname" -}}
{{- end -}}
{{- $_ := set $a "nodeAffinity" (dict "requiredDuringSchedulingIgnoredDuringExecution" (dict "nodeSelectorTerms" (list (dict "matchExpressions" $p.nodeAffinity)))) -}}
{{- with $p.tolerations -}}{{- $_ := set $a "tolerations" . -}}{{- end -}}
{{- end -}}
{{- /* The Cluster's own affinity (CNPG's AffinityConfiguration, verbatim)
       is laid over the profile's, key by key, so a Cluster is placed without
       placement.enabled, or past its profile. */ -}}
{{- $a = merge (deepCopy (.values.affinity | default dict)) $a -}}
{{- with $a }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end -}}

{{/*
The shared workload shape: ServiceAccount + Service + Deployment.

Call with a dict:
  root               $
  component          "manager" | "agent-<domain>" -- also the ServiceAccount/Service name suffix
  image              "clustarr" | "native" -- key under .Values.image
  command            the binary (pkg/binpath); every container names one, no image has an ENTRYPOINT
  args               list of container args
  values             the workload's values block (resources, consumerSlots, scheduling)
  replicas           the fixed replica count
  autoscaled         true for a domain whose HPA the manager owns (pkg/agentdomain): with
                     autoscaling.enabled the Deployment carries autoscale.clustarr.io/domain
                     and no spec.replicas; a soft hostname spread applies either way
  domain             that label's value
  natsSingleNodeFlag append --nats-single-node when the JetStream topology is single-node
                     (the manager only: agents never ensure topology)
  leaderElect        append --leader-elect (the manager only)
  nodeName           true for an agent: NODE_NAME from spec.nodeName, for its presence
                     report (ADR-0019 §5.3)
  data               true to mount the RWX /data volume read-write, with UMASK 002
  index              true to mount the RWO index volume at /var/lib/clustarr/index
  strategy           a Deployment strategy map, or "" for the apps/v1 default
  grace              terminationGracePeriodSeconds (longest AckWait drained + 25 s, spec §3.5.6)
  automemlimit       AUTOMEMLIMIT, the share of resources.limits.memory the binary
                     takes from its cgroup as its Go memory limit, for a process
                     whose FFmpeg or par2 allocates outside the Go heap ("0.60",
                     OD42); unset, automemlimit's own 0.9
  serviceType        the Service's type (default ClusterIP)
  extraPorts         list of (dict "name" "containerPort") before metrics and health
  extraServicePorts  list of (dict "name" "port" "targetPort") before metrics
  extraEnv / extraVolumeMounts / extraVolumes   lists, rendered as given
*/}}
{{- define "clustarr.workload" }}
{{- $root := .root }}
{{- $name := printf "%s-%s" (include "clustarr.fullname" $root) .component }}
{{- /* `and` stops at a false .autoscaled, so .Values.autoscaling is read
       only by a caller that asks for autoscaling. */}}
{{- $autoscaled := and .autoscaled $root.Values.autoscaling.enabled }}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ $name }}
  labels:
    {{- include "clustarr.labels" $root | nindent 4 }}
    app.kubernetes.io/component: {{ .component }}
{{- with $root.Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
---
apiVersion: v1
kind: Service
metadata:
  name: {{ $name }}
  labels:
    {{- include "clustarr.labels" $root | nindent 4 }}
    app.kubernetes.io/component: {{ .component }}
spec:
  type: {{ default "ClusterIP" .serviceType }}
  selector:
    {{- include "clustarr.selectorLabels" (dict "root" $root "component" .component) | nindent 4 }}
  ports:
  {{- range .extraServicePorts }}
  - name: {{ .name }}
    port: {{ .port }}
    targetPort: {{ .targetPort }}
    protocol: TCP
  {{- end }}
  - name: metrics
    port: 8443
    targetPort: metrics
    protocol: TCP
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ $name }}
  labels:
    {{- include "clustarr.labels" $root | nindent 4 }}
    app.kubernetes.io/component: {{ .component }}
    {{- if $autoscaled }}
    autoscale.clustarr.io/domain: {{ .domain }}
    {{- end }}
spec:
  {{- if $autoscaled }}
  # replicas omitted: the manager's autoscale reconciler owns this
  # Deployment's HPA. Created without it, it starts at 1; an explicit 0 would
  # leave it paused and never woken (spec §10.2.2).
  {{- else }}
  replicas: {{ .replicas }}
  {{- end }}
  {{- with .strategy }}
  strategy:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  selector:
    matchLabels:
      {{- include "clustarr.selectorLabels" (dict "root" $root "component" .component) | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "clustarr.labels" $root | nindent 8 }}
        app.kubernetes.io/component: {{ .component }}
      {{- with .podAnnotations }}
      annotations:
        {{- toYaml . | nindent 8 }}
      {{- end }}
    spec:
      serviceAccountName: {{ $name }}
      terminationGracePeriodSeconds: {{ .grace }}
      {{- with $root.Values.imagePullSecrets }}
      imagePullSecrets:
        {{- toYaml . | nindent 8 }}
      {{- end }}
      {{/*
        fsGroup/fsGroupChangePolicy are what make the kubelet chown a mounted
        volume to the pod's group. Every component that mounts a PVC needs
        them: a freshly provisioned PVC root is root:root 0755 on most block
        CSI drivers, and these pods run as uid 1000, so without the chown the
        first write fails and the pod crash-loops forever. The condition must
        therefore cover every flag that adds a persistentVolumeClaim volume
        below -- it read `if .data` alone, which left the release index's
        workload (the only one with "data" false and "index" true) with
        runAsUser: 1000 and no fsGroup, unable to create releases.db. The
        kustomize manifests set fsGroup on both.
        TestEveryPVCMountingWorkloadGetsFsGroup pins it.
      */}}
      securityContext:
        {{- if or .data .index }}
        {{- toYaml $root.Values.podSecurityContext | nindent 8 }}
        {{- else }}
        {{- omit $root.Values.podSecurityContext "fsGroup" "fsGroupChangePolicy" | toYaml | nindent 8 }}
        {{- end }}
      {{- with .initContainers }}
      initContainers:
      {{- toYaml . | nindent 6 }}
      {{- end }}
      containers:
      - name: {{ .component }}
        image: {{ include "clustarr.image" (dict "root" $root "which" .image) }}
        imagePullPolicy: {{ $root.Values.image.pullPolicy }}
        {{- with .command }}
        command:
        {{- toYaml (list .) | nindent 8 }}
        {{- end }}
        {{- $args := .args }}
        {{- if .leaderElect }}
        {{- $args = append $args "--leader-elect" }}
        {{- end }}
        {{- if and .natsSingleNodeFlag (eq (include "clustarr.natsSingleNode" $root) "true") }}
        {{- $args = append $args "--nats-single-node" }}
        {{- end }}
        {{- /* Every caller is the manager or an agent, which bind
               --metrics-secure; this template owns the metrics port below. */}}
        {{- if not $root.Values.metrics.secure }}
        {{- $args = append $args "--metrics-secure=false" }}
        {{- end }}
        args:
          {{- toYaml $args | nindent 8 }}
        env:
        - name: NATS_URL
          value: {{ include "clustarr.natsUrl" $root | quote }}
        {{- /* The manager alone puts the artwork's public URLs in status. */}}
        {{- include "clustarr.s3Env" (dict "root" $root "publicURL" (eq .component "manager")) | nindent 8 }}
        - name: POD_NAME
          valueFrom:
            fieldRef:
              fieldPath: metadata.name
        - name: POD_NAMESPACE
          valueFrom:
            fieldRef:
              fieldPath: metadata.namespace
        {{- if .nodeName }}
        - name: NODE_NAME
          valueFrom:
            fieldRef:
              fieldPath: spec.nodeName
        {{- end }}
        {{- if .data }}
        - name: UMASK
          value: "002"
        {{- end }}
        {{- /* Every binary takes a share of its cgroup's memory limit as its Go
               memory limit (github.com/KimMachineGun/automemlimit): 0.9, or
               the workload's .automemlimit, or the share the values set
               (manager.automemlimit, owner 2026-11-03). A workload's own
               goMemLimit (Go's syntax, e.g. 1GiB) wins over both; gogc sets
               GOGC (control-plane placement design §5.4.1). */}}
        {{- if .values.goMemLimit }}
        - name: GOMEMLIMIT
          value: {{ .values.goMemLimit | quote }}
        {{- else if .values.automemlimit }}
        - name: AUTOMEMLIMIT
          value: {{ .values.automemlimit | quote }}
        {{- else if .automemlimit }}
        - name: AUTOMEMLIMIT
          value: {{ .automemlimit | quote }}
        {{- end }}
        {{- with .values.gogc }}
        - name: GOGC
          value: {{ . | quote }}
        {{- end }}
        {{- /* gomaxprocs sets GOMAXPROCS over Go's container-aware default
               (at least 2): one P keeps a burst from spending a small CPU
               quota twice as fast (the architect, 2026-12-02: the manager at
               500m was throttled in 7% of its periods at 45m average). Not
               automaxprocs. */}}
        {{- with .values.gomaxprocs }}
        - name: GOMAXPROCS
          value: {{ . | quote }}
        {{- end }}
        {{- with .values.consumerSlots }}
        - name: CLUSTARR_CONSUMER_SLOTS
          value: {{ include "clustarr.consumerSlots" . | quote }}
        {{- end }}
        {{- with .extraEnv }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
        ports:
        {{- range .extraPorts }}
        - name: {{ .name }}
          containerPort: {{ .containerPort }}
          protocol: TCP
        {{- end }}
        - name: metrics
          containerPort: 8443
          protocol: TCP
        - name: health
          containerPort: 8081
          protocol: TCP
        livenessProbe:
          httpGet:
            path: /healthz
            port: health
          initialDelaySeconds: 15
          periodSeconds: 20
        readinessProbe:
          httpGet:
            path: /readyz
            port: health
          initialDelaySeconds: 5
          periodSeconds: 10
        resources:
          {{- toYaml .values.resources | nindent 10 }}
        securityContext:
          {{- toYaml $root.Values.securityContext | nindent 10 }}
        volumeMounts:
        {{- if .data }}
        - name: data
          mountPath: /data
        {{- end }}
        {{- if .index }}
        - name: index
          mountPath: /var/lib/clustarr/index
        {{- end }}
        - name: tmp
          mountPath: /tmp
        {{- include "clustarr.loggingMount" $root | nindent 8 }}
        {{- with .extraVolumeMounts }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
      {{- with (include "clustarr.placement" (dict "root" $root "values" .values "component" .component) | trim) }}
      {{- . | nindent 6 }}
      {{- end }}
      {{- if .autoscaled }}
      # Soft: a required anti-affinity would stall a RollingUpdate surge on a
      # single node (spec §10.2.1, OD33).
      topologySpreadConstraints:
      - maxSkew: 1
        topologyKey: kubernetes.io/hostname
        whenUnsatisfiable: ScheduleAnyway
        labelSelector:
          matchLabels:
            {{- include "clustarr.selectorLabels" (dict "root" $root "component" .component) | nindent 12 }}
      {{- end }}
      volumes:
      {{- if .data }}
      - name: data
        persistentVolumeClaim:
          claimName: {{ default (printf "%s-data" (include "clustarr.fullname" $root)) $root.Values.storage.data.existingClaim }}
      {{- end }}
      {{- if .index }}
      - name: index
        persistentVolumeClaim:
          claimName: {{ default (printf "%s-index" (include "clustarr.fullname" $root)) $root.Values.storage.index.existingClaim }}
      {{- end }}
      # readOnlyRootFilesystem: true, so /tmp has to be a volume.
      - name: tmp
        emptyDir: {}
      {{- include "clustarr.loggingVolume" $root | nindent 6 }}
      {{- with .extraVolumes }}
      {{- toYaml . | nindent 6 }}
      {{- end }}
{{- end }}


{{/*
clustarr.libraryEnv is the library store's connection for one workload
(ADR-0024): CLUSTARR_LIBRARY_DSN from the Secret its identity names -- "who"
is manager, ui or readOnly -- falling back to the manager's, which falls
back to the rendered Cluster's app Secret. The manager also gets the role
names it grants when it migrates.

The reference is required, so the kubelet holds a container until the
Secret is there, with one exception: the manager's, where the manager's pod
declares the database (postgres.cnpg.enabled, ADR-0033; owner, 2026-12-30).
There the declaring init container is what waits: it ends only when this
Secret's key holds an address (--address-secret, the same Secret and key),
whoever writes it -- the operator, External Secrets, the declaration's own
password -- and the manager starts after it. Optional nowhere else: a pod
with no such init container that started without its address would run
without one until its next restart, since the environment is read once.

The same key is mounted as a file (clustarr.libraryVolumes,
clustarr.libraryMounts), and CLUSTARR_LIBRARY_DSN_FILE names it: the
process reads its address there for every connection it opens, so a
password that is rotated -- External Secrets on a refreshInterval, a
person -- is followed with no restart (owner, 2026-12-30). The kubelet
rewrites a mounted Secret within a minute or so of its change; the
environment variable is what the Secret held when the container started,
and stands only while the file holds nothing, which is the declaring
manager's first minute: its volume is optional as its reference is, so it
is mounted empty before the init container has had the Secret made.
*/}}
{{- define "clustarr.librarySecret" -}}
{{- $root := .root -}}
{{- $lib := $root.Values.library -}}
{{- $name := default (printf "%s-postgres-app" (include "clustarr.fullname" $root)) $lib.existingSecret -}}
{{- $key := default "uri" $lib.secretKey -}}
{{- if ne .who "manager" -}}
{{- $own := index $lib .who | default dict -}}
{{- $name = default $name $own.existingSecret -}}
{{- $key = default $key $own.secretKey -}}
{{- end -}}
{{- $at := dict "name" (default "library" .as) "secret" $name "key" $key -}}
{{- if and (eq .who "manager") $root.Values.postgres.cnpg.enabled (or $root.Values.postgres.enabled $lib.cluster) -}}
{{- $_ := set $at "optional" true -}}
{{- end -}}
{{- toYaml $at -}}
{{- end -}}

{{- define "clustarr.libraryVolumes" -}}
{{- include "clustarr.addressVolume" (include "clustarr.librarySecret" . | fromYaml) -}}
{{- end -}}

{{- define "clustarr.libraryMounts" -}}
{{- include "clustarr.addressMount" (include "clustarr.librarySecret" . | fromYaml) -}}
{{- end -}}

{{- define "clustarr.libraryEnv" -}}
{{- $root := .root -}}
{{- $lib := $root.Values.library -}}
{{- $at := include "clustarr.librarySecret" . | fromYaml -}}
{{- $ref := dict "name" $at.secret "key" $at.key -}}
{{- if $at.optional -}}
{{- $_ := set $ref "optional" true -}}
{{- end -}}
{{- $env := list
      (dict "name" "CLUSTARR_LIBRARY_DSN" "valueFrom" (dict "secretKeyRef" $ref))
      (dict "name" "CLUSTARR_LIBRARY_DSN_FILE" "value" (include "clustarr.addressFile" $at)) -}}
{{- if eq .who "manager" -}}
{{- with ($lib.ui | default dict).role -}}
{{- $env = append $env (dict "name" "CLUSTARR_LIBRARY_UI_ROLE" "value" .) -}}
{{- end -}}
{{- with ($lib.readOnly | default dict).role -}}
{{- $env = append $env (dict "name" "CLUSTARR_LIBRARY_READ_ROLE" "value" .) -}}
{{- end -}}
{{- with ($lib.livetv | default dict).role -}}
{{- $env = append $env (dict "name" "CLUSTARR_LIVETV_DB_ROLE" "value" .) -}}
{{- end -}}
{{- end -}}
{{- toYaml $env -}}
{{- end -}}

{{/*
clustarr.livetvDBEnv is the Live TV executor's database address (the Live
TV rows design, 2026-12-03): CLUSTARR_LIVETV_DSN from library.livetv's
Secret, falling back to the manager's, which falls back to the rendered
Cluster's app Secret. Required, as every address but the declaring
manager's is (clustarr.libraryEnv; owner, 2026-12-30): it was optional
until then, and an executor started before the Secret was written -- a
first install, a password External Secrets had not made yet -- ran without
rows until its next restart. Every install has the Secret this falls back
to, since the manager cannot start without it.

The key is mounted as a file too (clustarr.livetvDBVolumes,
clustarr.livetvDBMounts), named by CLUSTARR_LIVETV_DSN_FILE and read for
every connection, as the library store's is (clustarr.libraryEnv).
*/}}
{{- define "clustarr.livetvDBSecret" -}}
{{- include "clustarr.librarySecret" (dict "root" .root "who" "livetv" "as" "livetv") -}}
{{- end -}}

{{- define "clustarr.livetvDBEnv" -}}
{{- $at := include "clustarr.livetvDBSecret" . | fromYaml -}}
{{- toYaml (list
      (dict "name" "CLUSTARR_LIVETV_DSN" "valueFrom" (dict "secretKeyRef" (dict "name" $at.secret "key" $at.key)))
      (dict "name" "CLUSTARR_LIVETV_DSN_FILE" "value" (include "clustarr.addressFile" $at))) -}}
{{- end -}}

{{- define "clustarr.livetvDBVolumes" -}}
{{- include "clustarr.addressVolume" (include "clustarr.livetvDBSecret" . | fromYaml) -}}
{{- end -}}

{{- define "clustarr.livetvDBMounts" -}}
{{- include "clustarr.addressMount" (include "clustarr.livetvDBSecret" . | fromYaml) -}}
{{- end -}}

{{/*
A database's address as a file: one key of a Secret, mounted, which the
kubelet rewrites when the Secret changes and a process reads for every
connection it opens (pkg/postgres, File). Each takes
(dict "name" <library, index or livetv> "secret" <the Secret> "key" <its
key> "optional" <true where the pod may start before the Secret>):
clustarr.addressFile is the file's path, clustarr.addressVolume the pod's
volume and clustarr.addressMount the container's mount, the last two as
lists of one. The volume is the whole directory, never a subPath: a
subPath mount is not rewritten.
*/}}
{{- define "clustarr.addressFile" -}}
/var/run/secrets/clustarr/{{ .name }}/address
{{- end -}}

{{- define "clustarr.addressVolume" -}}
{{- $secret := dict "secretName" .secret "items" (list (dict "key" .key "path" "address")) -}}
{{- if .optional -}}
{{- $_ := set $secret "optional" true -}}
{{- end -}}
{{- toYaml (list (dict "name" (printf "%s-address" .name) "secret" $secret)) -}}
{{- end -}}

{{- define "clustarr.addressMount" -}}
{{- toYaml (list (dict "name" (printf "%s-address" .name) "mountPath" (printf "/var/run/secrets/clustarr/%s" .name) "readOnly" true)) -}}
{{- end -}}
