/*
Copyright 2025 Floris Feddema.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MediaLibrarySpec defines the desired state of MediaLibrary
type MediaLibrarySpec struct {
	// AllowedNamespaces lists other namespaces whose workloads may use this MediaLibrary.
	// The MediaLibrary's own namespace is always allowed. The operator creates a mirror
	// PersistentVolume and claim in each listed namespace that exists, so the backing
	// storage must support mirroring.
	// +kubebuilder:validation:Optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	AllowedNamespaces []string `json:"allowedNamespaces,omitempty"`

	// MirrorNodeStageSecretRef overrides the node stage Secret of CephFS mirrors.
	// By default, mirrors reference the node stage Secret of the library's volume.
	// CephFS mirrors are static ceph-csi volumes, which mount with user credentials
	// (userID and userKey); set this for volumes whose Secret only holds admin
	// credentials, such as volumes provisioned by Rook. The operator never reads the Secret.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:XValidation:rule="has(self.name) && self.name != '' && has(self.namespace) && self.namespace != ''",message="name and namespace are required"
	MirrorNodeStageSecretRef *corev1.SecretReference `json:"mirrorNodeStageSecretRef,omitempty"`

	// PVC defines the PersistentVolumeClaim to use for the MediaLibrary.
	// +kubebuilder:validation:Required
	PVC MediaLibraryPVC `json:"pvc"`

	// Access grants workloads access through a shared group.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="access is immutable"
	Access MediaLibraryAccess `json:"access"`
}

// MediaLibraryAccess defines group-based access to shared media.
type MediaLibraryAccess struct {
	// SharedGroupID is the numeric group ID that can access the media.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4294967294
	SharedGroupID int64 `json:"sharedGroupId"`
}

// MediaLibraryPVC defines the PersistentVolumeClaim to use for the MediaLibrary.
type MediaLibraryPVC struct {
	// PVCName is name of a pre-existing PersistentVolumeClaim to use for the MediaLibrary.
	// +kubebuilder:validation:Optional
	PVCName *string `json:"pvcName,omitempty"`

	// Size defines the size of the PersistentVolumeClaim to create for the MediaLibrary.
	// +kubebuilder:validation:Optional
	Size resource.Quantity `json:"size"`

	// StorageClassName is the name of the StorageClass to use for the PersistentVolumeClaim.
	// +kubebuilder:validation:Optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="Value is immutable"
	StorageClassName *string `json:"storageClassName,omitempty"`

	// Annotations to add to the PersistentVolumeClaim.
	// +kubebuilder:validation:Optional
	Annotations map[string]string `json:"annotations,omitempty"`

	// +kubebuilder:validation:XValidation:rule="has(self.pvcName) or has(self.resources)",message="Either pvcName or resources must be set"
	// +kubebuilder:validation:XValidation:rule="!(has(self.pvcName) and (has(self.resources) or has(self.storageClassName) or has(self.annotations))",message="Only pvcName or resources/storageClassName/annotations can be set, not both"
}

// MediaLibraryStatus defines the observed state of MediaLibrary
type MediaLibraryStatus struct {
	// Conditions represent the latest available observations of an object's state
	// +kubebuilder:subresource:status
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// EffectivePVC is the name of the PersistentVolumeClaim used for this MediaLibrary.
	EffectivePVC *string `json:"effectivePVC,omitempty"`

	// Initialized indicates whether the MediaLibrary has been initialized.
	// +kubebuilder:default:=false
	Initialized bool `json:"initialized,omitempty"`

	// Mirrors reports the mirror claim for each allowed namespace.
	// +optional
	// +listType=map
	// +listMapKey=namespace
	Mirrors []MediaLibraryMirror `json:"mirrors,omitempty"`
}

// MediaLibraryMirrorPhase describes the state of a mirror claim.
// +kubebuilder:validation:Enum=Pending;Bound;NamespaceNotFound;Unsupported;Conflict
type MediaLibraryMirrorPhase string

const (
	// MirrorPending means the mirror is waiting for the source volume or for its claim to bind.
	MirrorPending MediaLibraryMirrorPhase = "Pending"
	// MirrorBound means the mirror claim is bound and can be mounted.
	MirrorBound MediaLibraryMirrorPhase = "Bound"
	// MirrorNamespaceNotFound means the allowed namespace does not exist.
	MirrorNamespaceNotFound MediaLibraryMirrorPhase = "NamespaceNotFound"
	// MirrorUnsupported means the library's storage backend cannot be mirrored.
	MirrorUnsupported MediaLibraryMirrorPhase = "Unsupported"
	// MirrorConflict means an object the operator does not manage occupies the mirror's name.
	MirrorConflict MediaLibraryMirrorPhase = "Conflict"
)

// MediaLibraryMirror reports the mirror of a MediaLibrary in an allowed namespace.
type MediaLibraryMirror struct {
	// Namespace is the allowed namespace that holds the mirror claim.
	Namespace string `json:"namespace"`

	// ClaimName is the name of the mirror PersistentVolumeClaim.
	ClaimName string `json:"claimName"`

	// VolumeName is the name of the mirror PersistentVolume.
	// +optional
	VolumeName string `json:"volumeName,omitempty"`

	// Phase is the state of the mirror.
	Phase MediaLibraryMirrorPhase `json:"phase"`

	// Message explains the phase.
	// +optional
	Message string `json:"message,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ml
// +kubebuilder:printcolumn:name="PVC",type=string,JSONPath=`.status.actualPVCName`,description="The name of the PersistentVolumeClaim"
// +kubebuilder:printcolumn:name="Size",type=date,JSONPath=`.status.resources.requests.storage`,description="The size of the MediaLibrary"
// +kubebuilder:resource:scope=Namespaced

// MediaLibrary is the Schema for the medialibraries API
type MediaLibrary struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   MediaLibrarySpec   `json:"spec,omitempty"`
	Status MediaLibraryStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// MediaLibraryList contains a list of MediaLibrary
type MediaLibraryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MediaLibrary `json:"items"`
}
