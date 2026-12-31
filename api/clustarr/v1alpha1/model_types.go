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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ModelEngine is the engine a Model's weights are run by.
//
// +kubebuilder:validation:Enum=LlamaCpp
type ModelEngine string

// ModelEngineLlamaCpp is llama.cpp, called by clustarr's own server
// (cmd/model), the one engine (ADR-0035).
const ModelEngineLlamaCpp ModelEngine = "LlamaCpp"

// ModelLazyLoad is how the tensors a model's architecture marks for it are
// read.
//
// +kubebuilder:validation:Enum=Off;Auto;On
type ModelLazyLoad string

// The ways lazy tensors are read.
const (
	// ModelLazyLoadOff reads them whole into memory at load.
	ModelLazyLoadOff ModelLazyLoad = "Off"
	// ModelLazyLoadAuto reads rows on demand of those over 4 GiB.
	ModelLazyLoadAuto ModelLazyLoad = "Auto"
	// ModelLazyLoadOn reads their rows from the file on demand.
	ModelLazyLoadOn ModelLazyLoad = "On"
)

// ModelMode is when a Model is awake.
//
// +kubebuilder:validation:Enum=Auto;Awake;Asleep
type ModelMode string

// A Model's modes (model host design §5.4).
const (
	// ModelModeAuto wakes the model when something holds it and puts it to
	// sleep once nothing has for spec.sleepAfter.
	ModelModeAuto ModelMode = "Auto"
	// ModelModeAwake keeps the model's pod up whatever the holds.
	ModelModeAwake ModelMode = "Awake"
	// ModelModeAsleep keeps the model with no pod, and a hold on it is
	// answered with that.
	ModelModeAsleep ModelMode = "Asleep"
)

// ModelPhase is what a Model's pod is doing.
//
// +kubebuilder:validation:Enum=Asleep;Waking;Ready;Failed
type ModelPhase string

// A Model's phases (model host design §5.4).
const (
	// ModelPhaseAsleep is a model with no pod.
	ModelPhaseAsleep ModelPhase = "Asleep"
	// ModelPhaseWaking is a model whose pod is not ready yet.
	ModelPhaseWaking ModelPhase = "Waking"
	// ModelPhaseReady is a model that answers.
	ModelPhaseReady ModelPhase = "Ready"
	// ModelPhaseFailed is a model that did not become ready within
	// spec.wakeDeadline; the Ready condition says why. Its pod is kept, and
	// the model is Ready when the pod is.
	ModelPhaseFailed ModelPhase = "Failed"
)

// ConditionModelHeld is on a Model while something holds it; its message
// says who and why. It is absent otherwise.
const (
	ConditionModelHeld = "Held"
	ReasonModelHeld    = "Held"
)

// Reasons of a Model's Ready condition. ReasonModelUnschedulable and the
// container's own reason (ImagePullBackOff, CrashLoopBackOff, ...) are what
// a Waking or Failed model reports of its pod.
const (
	ReasonModelReady         = "Ready"
	ReasonModelAsleep        = "Asleep"
	ReasonModelWaking        = "Waking"
	ReasonModelUnschedulable = "Unschedulable"
	ReasonModelNotReady      = "NotReady"
	// ReasonModelNamespace is a Model outside the manager's namespace: the
	// chart's Service, which gives a model its address, is there only.
	ReasonModelNamespace = "WrongNamespace"
)

// ModelGPU schedules a model's pod onto a GPU.
type ModelGPU struct {
	// Count is the number of GPUs (or GPU time slices) requested.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=8
	Count int32 `json:"count,omitempty"`

	// RuntimeClassName is the RuntimeClass the pod runs under.
	// +optional
	// +kubebuilder:default="nvidia"
	// +kubebuilder:validation:MaxLength=253
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
}

// ModelPlacement says where a model's pod may run.
type ModelPlacement struct {
	// NodeSelector constrains the pod to matching nodes.
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// Tolerations are applied to the pod.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// PriorityClassName is the pod's PriorityClass.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	PriorityClassName string `json:"priorityClassName,omitempty"`
}

// ModelCache is the volume claim an hf:// model's weights are downloaded
// to, once, by the engine. It cannot be changed once the Model exists: a
// claim's class cannot change and a smaller size is refused.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="cache cannot be changed; delete the Model and its claim to move the weights"
type ModelCache struct {
	// StorageClassName is the claim's storage class; unset is the cluster's
	// default.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	StorageClassName *string `json:"storageClassName,omitempty"`

	// Size is the claim's size. A Go client always sends a Quantity, so the
	// model controller floors a zero one to this default.
	// +optional
	// +kubebuilder:default="100Gi"
	Size resource.Quantity `json:"size,omitempty"`
}

// ModelSecretRef names a Secret in the Model's namespace whose key "token"
// is the Hugging Face token a gated repository needs.
type ModelSecretRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// ModelSpec defines a served language model (ADR-0035; model host design
// §5.1).
//
// +kubebuilder:validation:XValidation:rule="!self.source.startsWith('pvc://') || !has(self.sourceSecretRef)",message="sourceSecretRef is for an hf:// source"
type ModelSpec struct {
	// Source is where the weights are: "hf://<owner>/<repository>[:<quant>]",
	// which the engine downloads to spec.cache on its first start, or
	// "pvc://<claim>/<path to a .gguf file>", a file on a claim that is
	// already in the Model's namespace, mounted read-only.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^(hf://[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*(:[A-Za-z0-9._-]+)?|pvc://[a-z0-9]([-a-z0-9.]*[a-z0-9])?/.+\.gguf)$`
	Source string `json:"source"`

	// SourceSecretRef names the Secret holding a gated repository's token.
	// +optional
	SourceSecretRef *ModelSecretRef `json:"sourceSecretRef,omitempty"`

	// Engine is the engine that runs the weights.
	// +optional
	// +kubebuilder:default=LlamaCpp
	Engine ModelEngine `json:"engine,omitempty"`

	// ContextTokens is the context each slot gets, in tokens. Zero leaves
	// the engine's default (8192).
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=4194304
	ContextTokens int32 `json:"contextTokens,omitempty"`

	// Slots is the number of requests answered at once, each with its own
	// contextTokens of context.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=16
	Slots int32 `json:"slots,omitempty"`

	// Threads is the number of CPU threads; zero leaves it to the engine.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=256
	Threads int32 `json:"threads,omitempty"`

	// GPULayers is how many of the model's layers are put on the GPU;
	// unset is all of them with spec.gpu and none without.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=999
	GPULayers *int32 `json:"gpuLayers,omitempty"`

	// CPUExpertLayers keeps, for a mixture-of-experts model, the expert
	// tensors of that many first layers in host memory (llama.cpp's
	// --n-cpu-moe).
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=512
	CPUExpertLayers int32 `json:"cpuExpertLayers,omitempty"`

	// CPUTensors are tensor name patterns kept in host memory (llama.cpp's
	// --override-tensor <pattern>=CPU).
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	CPUTensors []string `json:"cpuTensors,omitempty"`

	// LazyLoad is how tensors an architecture marks for it are read: Off
	// reads them whole into memory at load, On reads rows from the file on
	// demand, Auto is On for those over 4 GiB; unset is the engine's
	// default.
	// +optional
	LazyLoad ModelLazyLoad `json:"lazyLoad,omitempty"`

	// Resources is the pod's requests and limits. The memory limit covers
	// the weights the engine maps from disk as well as the process: under
	// a smaller one the kernel drops pages of the file the model is
	// reading.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// GPU schedules the pod onto a GPU; unset runs it on the CPU.
	// +optional
	GPU *ModelGPU `json:"gpu,omitempty"`

	// Placement says where the pod may run.
	// +optional
	Placement ModelPlacement `json:"placement,omitempty"`

	// Cache is the claim an hf:// source is downloaded to. A pvc:// source
	// has none.
	// +optional
	Cache *ModelCache `json:"cache,omitempty"`

	// Mode is when the model is awake: Auto wakes it when something needs it
	// and puts it to sleep after sleepAfter, Awake keeps its pod up, Asleep
	// keeps it with none.
	// +optional
	// +kubebuilder:default=Auto
	Mode ModelMode `json:"mode,omitempty"`

	// SleepAfter is how long a model in mode Auto stays up once nothing
	// needs it. Zero puts it to sleep at once.
	// +optional
	// +kubebuilder:default="5m"
	SleepAfter *metav1.Duration `json:"sleepAfter,omitempty"`

	// WakeAhead is how long before work that is foreseen, a person's
	// recommendation turn, a model in mode Auto is woken for it. Zero wakes
	// it when the work is due.
	// +optional
	// +kubebuilder:default="2m"
	WakeAhead *metav1.Duration `json:"wakeAhead,omitempty"`

	// WakeDeadline is how long a wake may take before the model is Failed.
	// A first start downloads the weights, and may pass it: the pod is
	// kept and the model is Ready when the download is done.
	// +optional
	// +kubebuilder:default="10m"
	WakeDeadline *metav1.Duration `json:"wakeDeadline,omitempty"`
}

// ModelStatus is the observed state of a Model, written by the manager's
// model controller alone (field manager clustarr-model).
type ModelStatus struct {
	// Phase is what the model's pod is doing.
	// +optional
	Phase ModelPhase `json:"phase,omitempty"`

	// Since is when the model entered Phase.
	// +optional
	Since *metav1.Time `json:"since,omitempty"`

	// URL is the server's root, without /v1: where a caller inside the
	// cluster asks the model while it is Ready.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	URL string `json:"url,omitempty"`

	// Node is the node the model's pod is on, while it has one.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Node string `json:"node,omitempty"`

	// Holds is how many callers need the model now.
	// +optional
	Holds int32 `json:"holds,omitempty"`

	// LastHeld is when the last hold on the model ended.
	// +optional
	LastHeld *metav1.Time `json:"lastHeld,omitempty"`

	// Conditions: Ready, whose reason and message say why a model is not,
	// and Held, while something holds it, whose message says who and why.
	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=8
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Model is a served language model (ADR-0035): the manager runs it as a
// StatefulSet of one engine pod or none, with a claim for its weights.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:ac:generate=true
// +kubebuilder:resource:scope=Namespaced,categories=clustarr
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 50",message="a Model's name is at most 50 characters: its pod is named after it"
// +kubebuilder:printcolumn:name="Mode",type="string",JSONPath=".spec.mode"
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Holds",type="integer",JSONPath=".status.holds"
// +kubebuilder:printcolumn:name="Node",type="string",JSONPath=".status.node"
// +kubebuilder:printcolumn:name="Since",type="date",JSONPath=".status.since"
// +kubebuilder:printcolumn:name="Source",type="string",JSONPath=".spec.source",priority=1
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
type Model struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModelSpec   `json:"spec,omitempty"`
	Status ModelStatus `json:"status,omitempty"`
}

// ModelList contains a list of Model.
//
// +kubebuilder:object:root=true
// +kubebuilder:ac:generate=true
type ModelList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Model `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Model{}, &ModelList{})
}
