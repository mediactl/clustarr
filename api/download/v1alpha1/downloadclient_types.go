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

package v1alpha1

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// Condition types reported on a DownloadClient.
const (
	// DownloadClientConditionReady is True when the client is configured and usable.
	DownloadClientConditionReady = "Ready"
	// DownloadClientConditionEngineReady is True when every engine replica is ready.
	DownloadClientConditionEngineReady = "EngineReady"
	// DownloadClientConditionDiskSpaceOK is True when the client has room for new work.
	DownloadClientConditionDiskSpaceOK = "DiskSpaceOK"
	// DownloadClientConditionProxyUDPUnavailable is True when a torrent
	// engine's SOCKS5 proxy refuses UDP ASSOCIATE, so the DHT, uTP and UDP
	// trackers are off (ADR-0019 §6.7, §7.7), from the engine records.
	DownloadClientConditionProxyUDPUnavailable = "ProxyUDPUnavailable"
	// DownloadClientConditionQuotaOK is False when a metered usenet
	// provider has used nine tenths of its quotaBytes or more.
	DownloadClientConditionQuotaOK = "QuotaOK"
)

// Node annotations the DownloadClient controller reads for an engine's
// bandwidth budget (spec.usenet.bandwidth); each is a quantity in bits per
// second.
const (
	// NodeLinkSpeedAnnotation is the node's link ("2500M").
	NodeLinkSpeedAnnotation = "download.clustarr.io/link-speed"
	// NodeBandwidthRequestAnnotation is what an engine on the node is
	// always given, in place of bandwidth.requestPercent of the link.
	NodeBandwidthRequestAnnotation = "download.clustarr.io/bandwidth-request"
	// NodeBandwidthLimitAnnotation is what an engine on the node never
	// exceeds, in place of bandwidth.limitPercent of the link.
	NodeBandwidthLimitAnnotation = "download.clustarr.io/bandwidth-limit"
)

// HealthAction is what a usenet client does with a download whose article
// health falls below the abort threshold.
//
// +kubebuilder:validation:Enum=pause;delete
type HealthAction string

// Health actions.
const (
	// HealthActionPause pauses the download and waits for operator input,
	// NZBGet's HealthCheck=pause: the grab reads phase Paused with the
	// engine's message saying why. Resuming it (the item's
	// download.clustarr.io/resume) continues it without the health check;
	// removing it, or blocklisting it, gives up on it.
	HealthActionPause HealthAction = "pause"
	// HealthActionDelete fails the download with reason missingArticles,
	// which blocklists the release and removes the job from the engine.
	HealthActionDelete HealthAction = "delete"
)

// TorrentSpec configures the embedded anacrolix/torrent engine. It applies
// only when spec.protocol is torrent.
type TorrentSpec struct {
	// ListenPort is the TCP/uTP port the engine listens on for peers.
	// +optional
	// +kubebuilder:default=42069
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	ListenPort int32 `json:"listenPort,omitempty"`

	// PublicIP is the address advertised to peers and trackers when the engine
	// cannot discover it, e.g. behind NAT or a gateway. Unset means autodetect.
	// +optional
	PublicIP *string `json:"publicIP,omitempty"`

	// EnableDHT joins the distributed hash table for peer discovery.
	// +optional
	// +kubebuilder:default=true
	EnableDHT *bool `json:"enableDHT,omitempty"`

	// EnablePEX enables peer exchange with connected peers.
	// +optional
	// +kubebuilder:default=true
	EnablePEX *bool `json:"enablePEX,omitempty"`

	// MaxActive caps how many torrents may transfer at once per replica.
	// +optional
	// +kubebuilder:default=200
	// +kubebuilder:validation:Minimum=1
	MaxActive int32 `json:"maxActive,omitempty"`

	// MaxSeeding caps how many completed torrents seed at once per replica.
	// While more than that are seeding, the ones that have seeded longest
	// have their seed goal counted as met: they stop uploading, and what
	// follows is what follows any met goal -- one already imported is
	// removed with its data (removeCompleted), and one not yet imported
	// waits in publishDir for its import, uploading nothing. A torrent that
	// completes therefore takes a place from the one that has had the most
	// of its turn. Zero or unset means no cap. The engine reads it at start.
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxSeeding int32 `json:"maxSeeding,omitempty"`

	// DownloadLimitBps caps the aggregate download rate in bytes per second.
	// Zero or unset means unlimited.
	// +optional
	// +kubebuilder:validation:Minimum=0
	DownloadLimitBps int64 `json:"downloadLimitBps,omitempty"`

	// UploadLimitBps caps the aggregate upload rate in bytes per second.
	// Zero or unset means unlimited.
	// +optional
	// +kubebuilder:validation:Minimum=0
	UploadLimitBps int64 `json:"uploadLimitBps,omitempty"`

	// MaxUnverifiedBytes caps how many downloaded-but-unhashed bytes the engine
	// keeps in flight before it stops requesting more pieces.
	// +optional
	// +kubebuilder:default=134217728
	// +kubebuilder:validation:Minimum=0
	MaxUnverifiedBytes int64 `json:"maxUnverifiedBytes,omitempty"`

	// Seed is the default seed goal for torrents on this client. A grab may
	// override it with its own seed criteria.
	// +optional
	// +kubebuilder:default={ratio:"1",seedTime:"168h",packSeedTime:"336h",inactiveTime:"24h"}
	Seed *commonv1alpha1.SeedCriteria `json:"seed,omitempty"`

	// RemoveCompleted removes a torrent from the engine once it has been
	// imported and its seed goal is met: Sonarr's and Radarr's "Remove
	// Completed" download-client setting. It combines with each grab's
	// removeOnImport, and a torrent is removed only when both are true;
	// false keeps every imported torrent on the engine, uploading nothing
	// once its goal is met. The engine reads it on every reconcile.
	// +optional
	// +kubebuilder:default=true
	RemoveCompleted *bool `json:"removeCompleted,omitempty"`

	// StallTimeout is how long an unfinished, unpaused torrent may go without
	// downloading a byte before the engine fails it as stalled -- which
	// blocklists the release, so the redownload search looks elsewhere. It
	// is qBittorrent's stalledDL state ("no data is being received"; Sonarr
	// reports it as a Warning, "The download is stalled with no
	// connections") held for the whole window, and it covers a magnet whose
	// metadata never arrives. The clock restarts when the engine re-attaches
	// the torrent and when it is resumed, so neither a restart nor a pause is
	// counted against it. "0s" disables stall detection. The engine reads it
	// at start, so a change rolls the engine pods: their template carries a
	// hash of every setting read at start.
	// +optional
	// +kubebuilder:default="24h"
	StallTimeout *metav1.Duration `json:"stallTimeout,omitempty"`

	// Proxy sends the engine's traffic through a SOCKS5 proxy, as
	// qBittorrent's Connection > Proxy Server does: trackers, webseeds, the
	// engine's own .torrent fetches and, with peerConnections, every peer
	// connection -- UDP included, through the proxy's UDP ASSOCIATE. With a
	// proxy the engine accepts no incoming connection and runs no WebTorrent
	// (WebRTC cannot be proxied). Absent means no proxy. The engine reads it
	// at start, so a change rolls the engine pods.
	// +optional
	Proxy *TorrentProxy `json:"proxy,omitempty"`

	// Scratch keeps a torrent in a working area while it downloads, as
	// qBittorrent's "keep incomplete torrents in" does: once every wanted
	// piece is verified the engine moves it to publishDir and seeds it from
	// there, and only then does the grab read Completed. The placements
	// are the usenet engine's (ScratchSpec); a controller-made claim is one
	// per replica, a volumeName needs replicas 1, and an existingClaim is
	// mounted by every replica, so it must be ReadWriteMany when there are
	// more. Absent means no working area: a torrent downloads and seeds in
	// publishDir, as before. The engine reads it at start.
	// +optional
	Scratch *ScratchSpec `json:"scratch,omitempty"`

	// PublishDir is where torrents live once complete (with scratch) or
	// throughout (without), as <publishDir>/<category>/<name>; unset means
	// /data/torrents. It must be an absolute path under the data mount (the
	// controller refuses one that is not), so the importer can hard-link
	// it. The engine reads it at start.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:Pattern=`^/`
	PublishDir string `json:"publishDir,omitempty"`
}

// TorrentProxyType is the proxy protocol. Only SOCKS5 is implemented.
// +kubebuilder:validation:Enum=socks5
type TorrentProxyType string

// TorrentProxyTypeSOCKS5 is a SOCKS5 proxy (RFC 1928).
const TorrentProxyTypeSOCKS5 TorrentProxyType = "socks5"

// DefaultProxyDNSServer is TorrentProxy.DNSServer's default.
const DefaultProxyDNSServer = "1.1.1.1:53"

// TorrentProxy is a torrent engine's proxy, in qBittorrent's terms.
type TorrentProxy struct {
	// Type is the proxy protocol ("Type").
	// +optional
	// +kubebuilder:default=socks5
	Type TorrentProxyType `json:"type,omitempty"`

	// Host is the proxy's address or name ("Host").
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Host string `json:"host"`

	// Port is the proxy's port ("Port").
	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`

	// SecretRef names a Secret in the same namespace with the proxy's
	// credentials ("Authentication"), keys username and password. Absent
	// means the proxy is offered no authentication. The engine reads it at
	// start; a change to its data rolls the engine at the controller's next
	// periodic reconcile.
	// +optional
	SecretRef *corev1.LocalObjectReference `json:"secretRef,omitempty"`

	// HostnameLookup resolves names through the proxy ("Perform hostname
	// lookup via proxy"): a connection by name is sent to the proxy
	// unresolved, and every name the engine resolves itself (UDP trackers,
	// DHT bootstrap) goes over TCP through the proxy to dnsServer. Cluster
	// names (no dot, or ending in cluster.local, .svc or .local) are still
	// resolved by cluster DNS.
	// +optional
	// +kubebuilder:default=true
	HostnameLookup *bool `json:"hostnameLookup,omitempty"`

	// DNSServer is the resolver queried through the proxy for public names,
	// host:port. Mullvad's SOCKS server refuses its own resolver
	// (10.64.0.1:53), so the default is a public one.
	// +optional
	// +kubebuilder:default="1.1.1.1:53"
	// +kubebuilder:validation:MaxLength=261
	DNSServer string `json:"dnsServer,omitempty"`

	// PeerConnections connects to peers through the proxy ("Use proxy for
	// peer connections"). False proxies trackers, webseeds and fetches only,
	// and peers are dialled directly.
	// +optional
	// +kubebuilder:default=true
	PeerConnections *bool `json:"peerConnections,omitempty"`

	// UDP carries the DHT, uTP and UDP trackers through the proxy's UDP
	// ASSOCIATE, as libtorrent does. False, or a proxy that refuses UDP
	// ASSOCIATE, leaves those three off -- never direct, even with
	// peerConnections false -- and a refusal records a ProxyUDPUnavailable
	// Event on the DownloadClient. With peerConnections false and udp true,
	// the DHT and uTP run directly, like the peers, and only UDP trackers go
	// through the proxy.
	// +optional
	// +kubebuilder:default=true
	UDP *bool `json:"udp,omitempty"`
}

// DefaultStallTimeout is TorrentSpec.StallTimeout's default, restated for a
// DownloadClient built in Go that never saw the apiserver's defaulting.
//
// No *arr fails a stalled torrent by itself -- Sonarr and Radarr only warn,
// and the cleaners that do act (Decluttarr, Cleanuparr) count strikes over
// tens of minutes -- so the default is deliberately long: a day without a
// byte, the same span as the client's default seed inactiveTime. A false
// positive here blocklists a release for the release index's BlocklistTTL
// (90 days), which costs far more than waiting.
const DefaultStallTimeout = 24 * time.Hour

// NNTPProvider is one upstream usenet server. Providers are tried in priority
// order; backup providers are only used to repair missing articles.
type NNTPProvider struct {
	// Name identifies the provider within this client and keys the list.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Host is the NNTP server hostname.
	// +required
	// +kubebuilder:validation:MinLength=1
	Host string `json:"host"`

	// Port is the NNTP port.
	// +optional
	// +kubebuilder:default=563
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`

	// TLS enables implicit TLS on the connection.
	// +optional
	// +kubebuilder:default=true
	TLS *bool `json:"tls,omitempty"`

	// Connections is the maximum number of simultaneous connections allowed by
	// the provider's plan. Unset means 8, or, for a provider that names a
	// pool, the whole pool: there it is the most this one host may hold of
	// the pool's connections.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=256
	Connections int32 `json:"connections,omitempty"`

	// Pool names an entry of spec.usenet.connectionPools whose connections
	// this provider draws from together with every other provider naming
	// it: one account's hosts (a provider's regional servers) under the
	// one cap its plan states. Every engine pod, and every DownloadClient
	// naming the pool on the same login, shares it. A backup in a pool
	// stands in for the pool's primaries while none of them can be
	// reached, carrying whole transfers as a primary does.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Pool string `json:"pool,omitempty"`

	// SecretRef names a Secret in the same namespace holding the provider
	// credentials. Recognised keys: username, password. The engine reads it
	// at start, so a change to its data restarts the engine at the
	// controller's next periodic reconcile, within five minutes. grab
	// reads the Secret by name and does not watch Secrets, which would take
	// list and watch on every Secret in its scope.
	// +required
	SecretRef corev1.LocalObjectReference `json:"secretRef"`

	// Backup marks the provider as fill-only: it is used to fetch articles the
	// primary providers could not supply, never for the bulk of a download.
	// +optional
	Backup bool `json:"backup,omitempty"`

	// Priority orders providers of the same class; lower wins.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=50
	Priority int32 `json:"priority,omitempty"`

	// QuotaBytes is the transfer allowance of the provider's plan, counted
	// per account across every engine pod and across restarts. Unset means
	// unmetered.
	// +optional
	// +kubebuilder:validation:Minimum=0
	QuotaBytes *int64 `json:"quotaBytes,omitempty"`

	// QuotaPeriod is when quotaBytes starts again: Month (the calendar
	// month, UTC; the default) or Never (a block account, counted until it
	// is spent).
	// +optional
	// +kubebuilder:default=Month
	QuotaPeriod QuotaPeriod `json:"quotaPeriod,omitempty"`
}

// QuotaPeriod is when a provider's quotaBytes starts again.
// +kubebuilder:validation:Enum=Month;Never
type QuotaPeriod string

const (
	// QuotaPeriodMonth resets the count when the calendar month turns (UTC).
	QuotaPeriodMonth QuotaPeriod = "Month"
	// QuotaPeriodNever never resets it: a block account.
	QuotaPeriodNever QuotaPeriod = "Never"
)

// ConnectionPool is one connection budget several providers share
// (NNTPProvider.pool): the plan's cap across an account's hosts.
type ConnectionPool struct {
	// Name is what a provider's pool field names.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Connections is the most the pool's providers may hold together, on
	// every engine pod at once.
	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1024
	Connections int32 `json:"connections"`
}

// BandwidthSpec budgets what a usenet client's engines download at once
// (spec 2026-11-27 §5). Every rate is in bits per second ("250M", "2500M",
// "4G"). An engine's node states its link in the annotation
// download.clustarr.io/link-speed, and may state its own request and limit
// in download.clustarr.io/bandwidth-request and
// download.clustarr.io/bandwidth-limit; the percentages here apply where a
// node states none.
type BandwidthSpec struct {
	// DefaultLinkSpeed is the link of a node with no link-speed annotation.
	// Unset means 1G.
	// +optional
	DefaultLinkSpeed *resource.Quantity `json:"defaultLinkSpeed,omitempty"`

	// RequestPercent is the share of its node's link an engine is always
	// given.
	// +optional
	// +kubebuilder:default=25
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	RequestPercent int32 `json:"requestPercent,omitempty"`

	// LimitPercent is the share of its node's link an engine never
	// exceeds.
	// +optional
	// +kubebuilder:default=50
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	LimitPercent int32 `json:"limitPercent,omitempty"`

	// Total caps the engines' budgets together: the public link's share
	// downloads may use. Unset means no cap.
	// +optional
	Total *resource.Quantity `json:"total,omitempty"`

	// PerTransfer is the rate one transfer is planned at: an engine runs
	// its budget over perTransfer transfers at once, at least one and at
	// most maxActive. Unset means 250M.
	// +optional
	PerTransfer *resource.Quantity `json:"perTransfer,omitempty"`
}

// EngineAutoscale lets the controller set a usenet client's engine count
// from its backlog instead of spec.replicas (spec 2026-11-27 §8): one more
// engine while downloads wait for a transfer slot and every engine is
// full, and the highest ordinal drained and removed once the others can
// carry what is left.
//
// +kubebuilder:validation:XValidation:rule="!has(self.minReplicas) || self.minReplicas <= self.maxReplicas",message="autoscale.minReplicas must not exceed maxReplicas"
type EngineAutoscale struct {
	// MinReplicas is the fewest engines kept; 0 lets an idle client run
	// none.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=64
	MinReplicas *int32 `json:"minReplicas,omitempty"`

	// MaxReplicas is the most engines run, one a node.
	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=64
	MaxReplicas int32 `json:"maxReplicas"`
}

// PostProcessSpec controls what the usenet engine does with a completed
// download before it is handed to the importer.
type PostProcessSpec struct {
	// Par2 repairs the download from its par2 recovery volumes when articles
	// are missing or corrupt.
	// +optional
	// +kubebuilder:default=true
	Par2 *bool `json:"par2,omitempty"`

	// Unpack extracts rar/7z/zip archives after a successful repair.
	// +optional
	// +kubebuilder:default=true
	Unpack *bool `json:"unpack,omitempty"`

	// DeleteArchives removes the source archives and par2 volumes after a
	// successful unpack.
	// +optional
	// +kubebuilder:default=true
	DeleteArchives *bool `json:"deleteArchives,omitempty"`

	// CleanupPatterns lists glob patterns of junk files removed after unpack,
	// e.g. "*.nfo", "*sample*".
	// +optional
	// +kubebuilder:validation:MaxItems=64
	CleanupPatterns []string `json:"cleanupPatterns,omitempty"`
}

// DefaultScratchSizeLimit is ScratchSpec.SizeLimit's default, restated for
// a Go client, which always sends sizeLimit "0" and so never gets the
// kubebuilder default: the DownloadClient controller sizes the emptyDir or
// claim with it, and the usenet engine budgets its working area by it.
const DefaultScratchSizeLimit = "50Gi"

// ScratchSpec places and sizes the working area each usenet engine replica
// uses while downloading, repairing and unpacking. Exactly one placement
// applies, in this order of precedence: path (a directory on the shared
// data volume), existingClaim (a claim the operator made), storageClassName
// or volumeName (a claim the controller makes), or none of them (an emptyDir
// on node storage, which does not survive the pod).
//
// +kubebuilder:validation:XValidation:rule="!has(self.path) || (!has(self.existingClaim) && !has(self.storageClassName) && !has(self.volumeName))",message="scratch.path excludes existingClaim, storageClassName and volumeName"
// +kubebuilder:validation:XValidation:rule="!has(self.existingClaim) || (!has(self.storageClassName) && !has(self.volumeName))",message="scratch.existingClaim excludes storageClassName and volumeName"
type ScratchSpec struct {
	// SizeLimit is the capacity of the scratch volume. A Go client always
	// sends a Quantity, so the DownloadClient controller floors a zero one to
	// this default: a zero-byte scratch volume has no coherent meaning. A
	// usenet engine starts a transfer only while every started job's peak --
	// twice its size, for the articles and their unpacked copy, plus 1 GiB --
	// fits within it; the rest wait Queued. With path or existingClaim it is
	// not a budget.
	// +optional
	// +kubebuilder:default="50Gi"
	SizeLimit resource.Quantity `json:"sizeLimit,omitempty"`

	// StorageClassName selects the StorageClass of the claim the controller
	// creates for the scratch volume. Unset, with no other placement, means
	// an emptyDir backed by node storage is used instead of a PVC.
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// VolumeName binds the claim the controller creates to this existing
	// PersistentVolume (static binding), for example an NFS volume already
	// provisioned by hand. Set accessModes to ReadWriteMany for such a
	// volume. Without storageClassName the claim asks for no class, so no
	// dynamic provisioner competes for it.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	VolumeName string `json:"volumeName,omitempty"`

	// AccessModes of the claim the controller creates. Empty means
	// ReadWriteOnce.
	// +optional
	// +kubebuilder:validation:MaxItems=3
	AccessModes []corev1.PersistentVolumeAccessMode `json:"accessModes,omitempty"`

	// ExistingClaim mounts this PersistentVolumeClaim, in the same
	// namespace, as the scratch volume as it is. The controller creates
	// nothing and sizeLimit does not apply.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	ExistingClaim string `json:"existingClaim,omitempty"`

	// Path uses this directory on the engine's shared data volume as the
	// working area instead of mounting a scratch volume at all, for example
	// "/data/usenet/incomplete". It must be an absolute path under the data
	// mount (the controller refuses one that is not), and it must be on the
	// same filesystem as publishDir so publishing is one atomic rename.
	// Transfers, their manifests and checkpoints then survive a pod restart
	// and resume, at the cost of doing assembly and repair over that volume.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:Pattern=`^/`
	Path string `json:"path,omitempty"`
}

// UsenetSpec configures the NNTP engine. It applies only when spec.protocol
// is usenet.
//
// +kubebuilder:validation:XValidation:rule="self.providers.all(p, !has(p.pool) || (has(self.connectionPools) && self.connectionPools.exists(c, c.name == p.pool)))",message="a provider's pool must name an entry of connectionPools"
type UsenetSpec struct {
	// ConnectionPools are connection budgets several providers share: an
	// account whose plan caps its hosts together (NNTPProvider.pool). The
	// pool's providers must share one secretRef; the controller refuses a
	// pool that mixes logins.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=8
	ConnectionPools []ConnectionPool `json:"connectionPools,omitempty"`

	// Bandwidth budgets the engines' download rate by their nodes' links.
	// Unset means no budget: an engine runs maxActive transfers as fast as
	// its providers allow. Setting it also assigns a download to an engine
	// only when the engine has a transfer slot for it.
	// +optional
	Bandwidth *BandwidthSpec `json:"bandwidth,omitempty"`

	// Autoscale sets the engine count from the backlog; unset means
	// spec.replicas, fixed.
	// +optional
	Autoscale *EngineAutoscale `json:"autoscale,omitempty"`

	// Providers lists the NNTP servers the engine may use. At least one
	// non-backup provider is required.
	// +required
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	Providers []NNTPProvider `json:"providers"`

	// PostProcess controls par2 repair, unpacking and cleanup.
	// +optional
	PostProcess *PostProcessSpec `json:"postProcess,omitempty"`

	// PropagationDelay is how long after a release is published the engine
	// waits before starting it, so articles have time to propagate.
	// +optional
	PropagationDelay *metav1.Duration `json:"propagationDelay,omitempty"`

	// PreCheck verifies that the first articles of an NZB exist before the
	// engine commits to the download.
	// +optional
	PreCheck bool `json:"preCheck,omitempty"`

	// MaxActive is how many downloads transfer at once; the rest wait
	// their turn, the best priority class first, then the oldest. The
	// slots are divided among the non-backup providers in proportion to
	// their connections, at least one each, so every one of them carries
	// transfers at once. Unset means 2.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=32
	MaxActive *int32 `json:"maxActive,omitempty"`

	// MaxPostProcess is how many downloads verify, repair, unpack and
	// publish at once. Unset means 1.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=8
	MaxPostProcess *int32 `json:"maxPostProcess,omitempty"`

	// AbortHealthPercent is the article-health floor, as a whole percentage.
	// A download whose projected health falls below it triggers healthAction.
	// +optional
	// +kubebuilder:default=90
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	AbortHealthPercent int32 `json:"abortHealthPercent,omitempty"`

	// HealthAction is what happens when abortHealthPercent, or the NZB's own
	// par2 critical health, is breached -- during the transfer or at the
	// pre-check. See HealthActionPause and HealthActionDelete.
	// +optional
	// +kubebuilder:default=pause
	HealthAction HealthAction `json:"healthAction,omitempty"`

	// Scratch places and sizes the per-replica working area.
	// +optional
	Scratch *ScratchSpec `json:"scratch,omitempty"`

	// PublishDir is where finished content is published, as
	// <publishDir>/<category>/<name>; unset means the root of the engine's
	// data mount. It must be an absolute path under the data mount (the
	// controller refuses one that is not), for example
	// "/data/usenet/complete", so the importer, which mounts the same
	// volume, can read and hard-link it.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:Pattern=`^/`
	PublishDir string `json:"publishDir,omitempty"`

	// DownloadTimeout is how long a usenet download may take, from when it
	// was first added -- propagation wait, transfer, repair and unpack all
	// count, and so does time spent paused -- before the engine fails it
	// with reason timeout, which blocklists the release. Unset or "0s" means
	// no deadline, which is the default: neither SABnzbd nor NZBGet bounds a
	// whole job. The engine reads it at start, so a change rolls the engine
	// pod: its template carries a hash of every setting read at start.
	// +optional
	DownloadTimeout *metav1.Duration `json:"downloadTimeout,omitempty"`

	// StallTimeout is how long a transferring usenet download may go without
	// completing a single article before the engine fails it with reason
	// stalled, which blocklists the release -- the counterpart of
	// TorrentSpec.stallTimeout. Time spent paused or waiting for a provider
	// that cannot be asked does not count. Unset or "0s" means never, the
	// default. Read at start, so a change rolls the engine pod.
	// +optional
	StallTimeout *metav1.Duration `json:"stallTimeout,omitempty"`
}

// DirectSpec configures the direct engine (ADR-0031): files fetched over
// HTTP(S), each from the first of its sources that serves it whole. It
// applies only when spec.protocol is direct.
type DirectSpec struct {
	// MaxActive is how many downloads transfer at once; the rest wait
	// their turn, the best priority class first, then the oldest. Unset
	// means 2: a library site's mirrors are slow and refuse a client that
	// asks them for many files at once.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=16
	MaxActive *int32 `json:"maxActive,omitempty"`

	// MaxFileSize is the largest file the engine fetches; a larger one
	// fails as payloadUnavailable, which blocklists the release. Unset
	// means 8Gi, above every book and all but the longest audiobook.
	// +optional
	MaxFileSize *resource.Quantity `json:"maxFileSize,omitempty"`

	// SourceTimeout is how long one source may send nothing -- no response
	// headers, or no further byte of the body -- before the engine leaves
	// it for the next. Unset means 60s.
	// +optional
	SourceTimeout *metav1.Duration `json:"sourceTimeout,omitempty"`

	// Scratch places the working area the engine fetches into before it
	// publishes. Unset means an emptyDir.
	// +optional
	Scratch *ScratchSpec `json:"scratch,omitempty"`

	// PublishDir is where finished content is published, as
	// <publishDir>/<category>/<name>; unset means the root of the engine's
	// data mount. It must be an absolute path under the data mount (the
	// controller refuses one that is not), for example
	// "/data/direct/complete", so the importer, which mounts the same
	// volume, can read and hard-link it.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:Pattern=`^/`
	PublishDir string `json:"publishDir,omitempty"`

	// DownloadTimeout is how long a direct download may take, from when it
	// was first added, before the manager fails it with reason timeout,
	// which blocklists the release. Unset or "0s" means no deadline.
	// +optional
	DownloadTimeout *metav1.Duration `json:"downloadTimeout,omitempty"`

	// StallTimeout is how long a transferring direct download may go
	// without a byte before the manager fails it with reason stalled,
	// which blocklists the release. Time spent waiting for a transfer
	// slot does not count. Unset means 30m; "0s" means never.
	// +optional
	StallTimeout *metav1.Duration `json:"stallTimeout,omitempty"`
}

// DefaultDirectStallTimeout is DirectSpec.StallTimeout's default, restated
// in Go because the field is a pointer whose "0s" means never.
const DefaultDirectStallTimeout = 30 * time.Minute

// DownloadClientSpec defines the desired state of DownloadClient. Exactly one
// of torrent, usenet or direct is set, selected by protocol.
//
// +kubebuilder:validation:XValidation:rule="(self.protocol == 'torrent') == has(self.torrent) && (self.protocol == 'usenet') == has(self.usenet) && (self.protocol == 'direct') == has(self.direct)",message="exactly the member named by protocol must be set: torrent for torrent, usenet for usenet, direct for direct"
// +kubebuilder:validation:XValidation:rule="!has(self.direct) || !has(self.replicas) || self.replicas == 1",message="a direct client runs one engine: replicas must be 1"
// +kubebuilder:validation:XValidation:rule="!has(self.usenet) || !has(self.usenet.scratch) || !(has(self.usenet.scratch.volumeName) || has(self.usenet.scratch.existingClaim)) || ((!has(self.replicas) || self.replicas == 1) && !has(self.usenet.autoscale))",message="usenet.scratch.volumeName and existingClaim are one claim, so they need replicas == 1 and no autoscale"
// +kubebuilder:validation:XValidation:rule="!has(self.torrent) || !has(self.torrent.scratch) || !has(self.torrent.scratch.volumeName) || !has(self.replicas) || self.replicas == 1",message="torrent.scratch.volumeName binds one claim to one volume, so it needs replicas == 1"
type DownloadClientSpec struct {
	// Protocol selects which engine this client runs. It is immutable: change
	// the protocol by creating a new DownloadClient.
	// +required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="protocol is immutable"
	Protocol commonv1alpha1.Protocol `json:"protocol"`

	// Enabled turns the client off without deleting it. A disabled client keeps
	// its engine running for in-flight work but is not assigned new Downloads.
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`

	// Priority orders clients of the same protocol when grab picks one for a
	// grab; lower wins.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=50
	Priority int32 `json:"priority,omitempty"`

	// Replicas is the number of engine shards, backing a StatefulSet owned by
	// this client. Each grab is pinned to one ordinal for its lifetime (its
	// entry's engine). Usenet engines run one a node; with
	// usenet.autoscale the controller sets the count and this is ignored.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=64
	Replicas int32 `json:"replicas,omitempty"`

	// Categories maps a media kind to the subdirectory downloads of that kind
	// are written to. A kind with no entry uses the kind's own name.
	// +optional
	Categories map[string]string `json:"categories,omitempty"`

	// Torrent configures the torrent engine. Required when protocol is torrent.
	// +optional
	Torrent *TorrentSpec `json:"torrent,omitempty"`

	// Usenet configures the NNTP engine. Required when protocol is usenet.
	// +optional
	Usenet *UsenetSpec `json:"usenet,omitempty"`

	// Direct configures the direct engine. Required when protocol is direct.
	// +optional
	Direct *DirectSpec `json:"direct,omitempty"`

	// Resources is the resource requirements of each engine replica. When
	// it sets no memory limit the engine still gets one, its protocol's
	// default (the manager's --engine-memory-limit-usenet, 8Gi, or
	// --engine-memory-limit-torrent, 2Gi; 512Mi for a direct engine; or the
	// memory request when that is higher), with a 512Mi memory request when
	// it sets none. Its Go memory limit is 90% of the memory limit either way.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// NodeSelector constrains the engine replicas to matching nodes.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// Tolerations are applied to the engine replicas.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
}

// EngineStatus reports the workload backing a download client.
type EngineStatus struct {
	// WorkloadRef is the name of the StatefulSet running the engine, in the
	// same namespace as the DownloadClient.
	// +optional
	WorkloadRef string `json:"workloadRef,omitempty"`

	// Replicas is the number of engine replicas that currently exist.
	// +optional
	Replicas int32 `json:"replicas,omitempty"`

	// ReadyReplicas is the number of engine replicas that are ready.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// DesiredReplicas is the engine count the controller renders:
	// spec.replicas, or usenet.autoscale's answer.
	// +optional
	DesiredReplicas *int32 `json:"desiredReplicas,omitempty"`

	// Draining is the ordinal usenet.autoscale is emptying before it
	// removes it: it is given no new download.
	// +optional
	Draining *int32 `json:"draining,omitempty"`

	// Waiting is how many downloads wait for a free transfer slot on this
	// client's engines.
	// +optional
	Waiting int32 `json:"waiting,omitempty"`
}

// ProviderQuotaStatus is one metered usenet provider's use of its quota.
type ProviderQuotaStatus struct {
	// Name is the provider's name.
	// +required
	Name string `json:"name"`

	// UsedBytes is what every engine has read from the provider's account
	// in the current period.
	// +optional
	UsedBytes int64 `json:"usedBytes,omitempty"`

	// QuotaBytes is the provider's quotaBytes.
	// +optional
	QuotaBytes int64 `json:"quotaBytes,omitempty"`

	// PeriodStart is when the current period began.
	// +optional
	PeriodStart *metav1.Time `json:"periodStart,omitempty"`
}

// EngineBudgetStatus is one engine's bandwidth budget
// (spec.usenet.bandwidth).
type EngineBudgetStatus struct {
	// Engine is "<client>-<ordinal>".
	// +required
	Engine string `json:"engine"`

	// Node is the node the engine runs on.
	// +optional
	Node string `json:"node,omitempty"`

	// BudgetBps is the rate the engine holds itself to, in bits per
	// second.
	// +optional
	BudgetBps int64 `json:"budgetBps,omitempty"`

	// Transfers is how many transfers the engine runs at once under it.
	// +optional
	Transfers int32 `json:"transfers,omitempty"`

	// RateBps is the rate the engine last measured, in bits per second.
	// +optional
	RateBps int64 `json:"rateBps,omitempty"`
}

// DownloadClientStatus defines the observed state of DownloadClient.
type DownloadClientStatus struct {
	// ObservedGeneration is the spec generation this status was computed from.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Engine reports the StatefulSet backing this client.
	// +optional
	Engine *EngineStatus `json:"engine,omitempty"`

	// Active is the number of Downloads currently transferring on this client.
	// +optional
	Active int32 `json:"active,omitempty"`

	// Queued is the number of Downloads assigned to this client but not yet
	// transferring.
	// +optional
	Queued int32 `json:"queued,omitempty"`

	// Seeding is the number of Downloads seeding on this client. Torrent only.
	// +optional
	Seeding int32 `json:"seeding,omitempty"`

	// DownloadRateBps is the aggregate download rate in bytes per second.
	// +optional
	DownloadRateBps int64 `json:"downloadRateBps,omitempty"`

	// UploadRateBps is the aggregate upload rate in bytes per second.
	// +optional
	UploadRateBps int64 `json:"uploadRateBps,omitempty"`

	// FreeBytes is the free space remaining on the client's download volume.
	// +optional
	FreeBytes int64 `json:"freeBytes,omitempty"`

	// UnidentifiedTransfers counts transfers the engines hold with no claim
	// (ADR-0019 §6.7), from the engine records.
	// +optional
	UnidentifiedTransfers int32 `json:"unidentifiedTransfers,omitempty"`

	// Quotas reports each metered usenet provider's use of its quotaBytes.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	Quotas []ProviderQuotaStatus `json:"quotas,omitempty"`

	// Budgets reports each usenet engine's bandwidth budget.
	// +optional
	// +listType=map
	// +listMapKey=engine
	// +kubebuilder:validation:MaxItems=64
	Budgets []EngineBudgetStatus `json:"budgets,omitempty"`

	// ResyncSeq is the last resync the controller asked its engines for after
	// clustarr-transfers was recreated (ADR-0019 §6.7, "Resync").
	// +optional
	ResyncSeq int64 `json:"resyncSeq,omitempty"`

	// Conditions holds Ready, EngineReady, DiskSpaceOK, ProxyUDPUnavailable
	// and QuotaOK.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +patchStrategy=merge
	// +patchMergeKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// DownloadClient is a torrent or usenet download engine managed by grab.
// The controller owns a StatefulSet of spec.replicas engine pods; Downloads
// are assigned to this client and pinned to one of its ordinals.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,shortName=dlclient,categories=clustarr
// +kubebuilder:printcolumn:name="Protocol",type="string",JSONPath=".spec.protocol"
// +kubebuilder:printcolumn:name="Enabled",type="boolean",JSONPath=".spec.enabled"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Replicas",type="integer",JSONPath=".status.engine.readyReplicas"
// +kubebuilder:printcolumn:name="Active",type="integer",JSONPath=".status.active"
// +kubebuilder:printcolumn:name="Queued",type="integer",JSONPath=".status.queued",priority=1
// +kubebuilder:printcolumn:name="Unidentified",type="integer",JSONPath=".status.unidentifiedTransfers",priority=1
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
type DownloadClient struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DownloadClientSpec   `json:"spec,omitempty"`
	Status DownloadClientStatus `json:"status,omitempty"`
}

// DownloadClientList contains a list of DownloadClient.
//
// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true
type DownloadClientList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DownloadClient `json:"items"`
}

func init() {
	SchemeBuilder.Register(&DownloadClient{}, &DownloadClientList{})
}
