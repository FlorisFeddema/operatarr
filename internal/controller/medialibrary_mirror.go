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

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	lg "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	feddemadevv1alpha1 "github.com/FlorisFeddema/operatarr/api/v1alpha1"
)

const (
	// mirrorLibraryUIDLabel identifies the MediaLibrary that owns a mirror claim or volume.
	mirrorLibraryUIDLabel = "operatarr.feddema.dev/medialibrary-uid"
	// mirrorNamespaceLabel records the namespace a mirror volume serves.
	mirrorNamespaceLabel = "operatarr.feddema.dev/mirror-namespace"
	// mirrorLibraryAnnotation records the owning MediaLibrary as namespace/name.
	mirrorLibraryAnnotation = "operatarr.feddema.dev/medialibrary"

	typeMirrorsReady = "MirrorsReady"

	nfsCSIDriver    = "nfs.csi.k8s.io"
	cephFSCSIDriver = "cephfs.csi.ceph.com"

	// Volume attributes that csi-driver-nfs mounts from.
	nfsServerAttribute = "server"
	nfsShareAttribute  = "share"
	nfsSubDirAttribute = "subdir"

	// Volume attributes of ceph-csi CephFS volumes.
	cephFSClusterIDAttribute       = "clusterID"
	cephFSFsNameAttribute          = "fsName"
	cephFSStaticVolumeAttribute    = "staticVolume"
	cephFSTrue                     = "true"
	cephFSRootPathAttribute        = "rootPath"
	cephFSSubvolumePathAttribute   = "subvolumePath"
	cephFSEncryptedAttribute       = "encrypted"
	cephFSBackingSnapshotAttribute = "backingSnapshot"

	mirrorRequeueInterval = 15 * time.Second
)

// MirrorVolumeSelector selects the PersistentVolumes created as MediaLibrary mirrors.
// The manager limits its PersistentVolume cache to this selector.
func MirrorVolumeSelector() labels.Selector {
	requirement, err := labels.NewRequirement(mirrorLibraryUIDLabel, selection.Exists, nil)
	if err != nil {
		panic(err)
	}
	return labels.NewSelector().Add(*requirement)
}

// csiMirror builds the CSI source of a mirror named mirrorName from the library's volume.
type csiMirror func(source *corev1.CSIPersistentVolumeSource, mirrorName string,
	library *feddemadevv1alpha1.MediaLibrary) (*corev1.CSIPersistentVolumeSource, error)

// csiMirrorBackends lists the CSI drivers that can share a backing volume through
// several PersistentVolumes.
var csiMirrorBackends = map[string]csiMirror{
	nfsCSIDriver:    mirrorNFSCSIVolume,
	cephFSCSIDriver: mirrorCephFSCSIVolume,
}

func csiMirrorBackend(driver string) (csiMirror, bool) {
	if mirror, ok := csiMirrorBackends[driver]; ok {
		return mirror, true
	}
	// Rook names the CephFS driver <operator namespace>.cephfs.csi.ceph.com.
	if strings.HasSuffix(driver, "."+cephFSCSIDriver) {
		return mirrorCephFSCSIVolume, true
	}
	return nil, false
}

// mirrorVolumeSource returns the volume source for a mirror of the library's bound volume.
// Only CSI volumes can be mirrored. The returned error explains why a backend cannot be mirrored.
func mirrorVolumeSource(source *corev1.PersistentVolume, mirrorName string,
	library *feddemadevv1alpha1.MediaLibrary) (corev1.PersistentVolumeSource, error) {
	if source.Spec.CSI == nil {
		return corev1.PersistentVolumeSource{}, errors.New("only CSI volumes support mirrors; use a supported CSI driver")
	}
	mirror, ok := csiMirrorBackend(source.Spec.CSI.Driver)
	if !ok {
		return corev1.PersistentVolumeSource{}, fmt.Errorf("CSI driver %q does not support mirrors", source.Spec.CSI.Driver)
	}
	csi, err := mirror(source.Spec.CSI, mirrorName, library)
	if err != nil {
		return corev1.PersistentVolumeSource{}, err
	}
	return corev1.PersistentVolumeSource{CSI: csi}, nil
}

// mirrorNFSCSIVolume mirrors a csi-driver-nfs volume. The driver mounts from the
// server, share, and subdir volume attributes, so the mirror reuses them with its
// own handle; kubelet tracks mounts by handle and must not merge the two volumes.
func mirrorNFSCSIVolume(source *corev1.CSIPersistentVolumeSource, mirrorName string,
	_ *feddemadevv1alpha1.MediaLibrary) (*corev1.CSIPersistentVolumeSource, error) {
	var server, share, subDir string
	for key, value := range source.VolumeAttributes {
		switch strings.ToLower(key) {
		case nfsServerAttribute:
			server = value
		case nfsShareAttribute:
			share = value
		case nfsSubDirAttribute:
			subDir = value
		}
	}
	if server == "" || share == "" {
		return nil, errors.New("the NFS CSI volume must set the server and share volume attributes")
	}
	if strings.Contains(subDir, "${") {
		return nil, errors.New("the NFS CSI subdir uses a template that would resolve differently for the mirror")
	}

	mirror := source.DeepCopy()
	mirror.VolumeHandle = mirrorName
	mirror.ReadOnly = false
	return mirror, nil
}

// mirrorCephFSCSIVolume mirrors a ceph-csi CephFS volume as a static volume of the
// same path. A dynamically provisioned volume is looked up by its handle, which the
// mirror cannot reuse, so the mirror mounts the subvolume path that ceph-csi records
// in the subvolumePath attribute. Static volumes mount with user credentials.
func mirrorCephFSCSIVolume(source *corev1.CSIPersistentVolumeSource, mirrorName string,
	library *feddemadevv1alpha1.MediaLibrary) (*corev1.CSIPersistentVolumeSource, error) {
	attributes := source.VolumeAttributes
	if attributes[cephFSEncryptedAttribute] == cephFSTrue {
		return nil, errors.New("encrypted CephFS volumes cannot be mirrored")
	}
	if attributes[cephFSBackingSnapshotAttribute] == cephFSTrue {
		return nil, errors.New("snapshot-backed CephFS volumes cannot be mirrored")
	}

	static := attributes[cephFSStaticVolumeAttribute] == cephFSTrue
	rootPath := attributes[cephFSSubvolumePathAttribute]
	if static {
		rootPath = attributes[cephFSRootPathAttribute]
	}
	if rootPath == "" {
		return nil, errors.New("the CephFS volume does not record its subvolume path in the subvolumePath attribute")
	}
	if attributes[cephFSClusterIDAttribute] == "" || attributes[cephFSFsNameAttribute] == "" {
		return nil, errors.New("the CephFS volume must set the clusterID and fsName volume attributes")
	}

	secretRef := library.Spec.MirrorNodeStageSecretRef
	if secretRef == nil {
		secretRef = source.NodeStageSecretRef
	}
	if secretRef == nil {
		return nil, errors.New("the CephFS volume has no node stage Secret; set spec.mirrorNodeStageSecretRef")
	}

	mirrorAttributes := map[string]string{
		cephFSStaticVolumeAttribute: cephFSTrue,
		cephFSRootPathAttribute:     rootPath,
	}
	for _, key := range []string{cephFSClusterIDAttribute, cephFSFsNameAttribute,
		"mounter", "kernelMountOptions", "fuseMountOptions"} {
		if value, ok := attributes[key]; ok {
			mirrorAttributes[key] = value
		}
	}
	return &corev1.CSIPersistentVolumeSource{
		Driver:             source.Driver,
		VolumeHandle:       mirrorName,
		FSType:             source.FSType,
		VolumeAttributes:   mirrorAttributes,
		NodeStageSecretRef: secretRef.DeepCopy(),
	}, nil
}

// boundedName shortens name to the 253-character object name limit, keeping it unique with a hash suffix.
func boundedName(name string) string {
	const maxLength = 253
	if len(name) <= maxLength {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return name[:maxLength-9] + "-" + hex.EncodeToString(sum[:])[:8]
}

func mirrorClaimName(library *feddemadevv1alpha1.MediaLibrary) string {
	return boundedName(library.Namespace + "-" + library.Name)
}

func mirrorVolumeName(library *feddemadevv1alpha1.MediaLibrary, namespace string) string {
	return boundedName(fmt.Sprintf("operatarr-%s-%s", namespace, library.UID))
}

func isMirrorOf(object client.Object, library *feddemadevv1alpha1.MediaLibrary) bool {
	return object.GetLabels()[mirrorLibraryUIDLabel] == string(library.UID)
}

func mirrorMetadata(object client.Object, library *feddemadevv1alpha1.MediaLibrary, namespace string) {
	object.SetLabels(map[string]string{
		"app.kubernetes.io/managed-by": "operatarr",
		mirrorLibraryUIDLabel:          string(library.UID),
		mirrorNamespaceLabel:           namespace,
	})
	object.SetAnnotations(map[string]string{
		mirrorLibraryAnnotation: library.Namespace + "/" + library.Name,
	})
}

// mapMirrorToMediaLibrary enqueues the MediaLibrary that owns a mirror claim or volume.
func mapMirrorToMediaLibrary(_ context.Context, object client.Object) []reconcile.Request {
	namespace, name, ok := strings.Cut(object.GetAnnotations()[mirrorLibraryAnnotation], "/")
	if !ok || namespace == "" || name == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: namespace, Name: name}}}
}

// mapNamespaceToMediaLibraries enqueues the MediaLibraries that allow a namespace.
func (r *MediaLibraryReconciler) mapNamespaceToMediaLibraries(ctx context.Context, object client.Object) []reconcile.Request {
	libraries := &feddemadevv1alpha1.MediaLibraryList{}
	if err := r.List(ctx, libraries); err != nil {
		lg.FromContext(ctx).Error(err, "unable to list MediaLibrary resources for Namespace watch", "namespace", object.GetName())
		return nil
	}

	var requests []reconcile.Request
	for i := range libraries.Items {
		if slices.Contains(libraries.Items[i].Spec.AllowedNamespaces, object.GetName()) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&libraries.Items[i])})
		}
	}
	return requests
}

// mirrorNamespaces returns the allowed namespaces that need a mirror.
func (r *mediaLibraryReconcile) mirrorNamespaces() []string {
	namespaces := make([]string, 0, len(r.object.Spec.AllowedNamespaces))
	for _, namespace := range r.object.Spec.AllowedNamespaces {
		if namespace != r.object.Namespace {
			namespaces = append(namespaces, namespace)
		}
	}
	return namespaces
}

// removeMirrors deletes mirror claims outside keep, then mirror volumes whose claim is
// gone. It reports whether any mirror outside keep still exists.
func (r *mediaLibraryReconcile) removeMirrors(keep []string) (bool, error) {
	selector := client.MatchingLabels{mirrorLibraryUIDLabel: string(r.object.UID)}
	claims := &corev1.PersistentVolumeClaimList{}
	if err := r.List(r.ctx, claims, selector); err != nil {
		return false, fmt.Errorf("unable to list mirror claims: %w", err)
	}

	remaining := false
	claimNamespaces := map[string]bool{}
	for i := range claims.Items {
		claim := &claims.Items[i]
		if slices.Contains(keep, claim.Namespace) {
			continue
		}
		remaining = true
		claimNamespaces[claim.Namespace] = true
		if !claim.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(r.ctx, claim); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("unable to delete mirror claim %s: %w", client.ObjectKeyFromObject(claim), err)
		}
		logResourceOperation(r.log, "PersistentVolumeClaim", claim, "deleted")
	}

	volumes := &corev1.PersistentVolumeList{}
	if err := r.List(r.ctx, volumes, selector); err != nil {
		return false, fmt.Errorf("unable to list mirror volumes: %w", err)
	}
	for i := range volumes.Items {
		volume := &volumes.Items[i]
		namespace := volume.Labels[mirrorNamespaceLabel]
		if slices.Contains(keep, namespace) {
			continue
		}
		remaining = true
		// Delete the volume after its claim so consumers keep their data until they stop.
		if claimNamespaces[namespace] || !volume.DeletionTimestamp.IsZero() {
			continue
		}
		if err := r.Delete(r.ctx, volume); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("unable to delete mirror volume %s: %w", volume.Name, err)
		}
		logResourceOperation(r.log, "PersistentVolume", volume, "deleted")
	}
	return remaining, nil
}

// reconcileMirrors creates mirrors in allowed namespaces and reports them in status.
func (r *mediaLibraryReconcile) reconcileMirrors() (time.Duration, error) {
	namespaces := r.mirrorNamespaces()
	mirrors := make([]feddemadevv1alpha1.MediaLibraryMirror, 0, len(namespaces))
	requeue := false
	if len(namespaces) > 0 {
		source, phase, message, err := r.loadMirrorSource()
		if err != nil {
			return 0, err
		}
		requeue = phase == feddemadevv1alpha1.MirrorPending
		for _, namespace := range namespaces {
			mirror := feddemadevv1alpha1.MediaLibraryMirror{
				Namespace:  namespace,
				ClaimName:  mirrorClaimName(&r.object),
				VolumeName: mirrorVolumeName(&r.object, namespace),
				Phase:      phase,
				Message:    message,
			}
			if source != nil {
				if err := r.reconcileMirror(source, &mirror); err != nil {
					return 0, err
				}
			}
			mirrors = append(mirrors, mirror)
		}
	}

	if err := r.updateMirrorStatus(mirrors); err != nil {
		return 0, err
	}
	if requeue {
		return mirrorRequeueInterval, nil
	}
	return 0, nil
}

// loadMirrorSource returns the PersistentVolume bound to the library's claim. When it
// cannot be mirrored yet, it returns the phase and message to report instead.
func (r *mediaLibraryReconcile) loadMirrorSource() (*corev1.PersistentVolume, feddemadevv1alpha1.MediaLibraryMirrorPhase, string, error) {
	if !r.object.Status.Initialized {
		return nil, feddemadevv1alpha1.MirrorPending, "Waiting for the MediaLibrary to be initialized", nil
	}
	claim, err := getMediaLibraryPVC(r.Client, r.ctx, r.object)
	if err != nil {
		return nil, "", "", err
	}
	if claim.Status.Phase != corev1.ClaimBound || claim.Spec.VolumeName == "" {
		return nil, feddemadevv1alpha1.MirrorPending, fmt.Sprintf("Waiting for claim %q to bind", claim.Name), nil
	}

	source := &corev1.PersistentVolume{}
	if err := r.reader().Get(r.ctx, client.ObjectKey{Name: claim.Spec.VolumeName}, source); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, feddemadevv1alpha1.MirrorPending, fmt.Sprintf("Waiting for volume %q", claim.Spec.VolumeName), nil
		}
		return nil, "", "", fmt.Errorf("unable to fetch volume %q of claim %s: %w", claim.Spec.VolumeName, client.ObjectKeyFromObject(claim), err)
	}
	ref := source.Spec.ClaimRef
	if ref == nil || ref.UID != claim.UID || ref.Namespace != claim.Namespace || ref.Name != claim.Name {
		return nil, feddemadevv1alpha1.MirrorConflict, fmt.Sprintf("Volume %q is not bound to claim %q", source.Name, claim.Name), nil
	}
	if !slices.Contains(source.Spec.AccessModes, corev1.ReadWriteMany) {
		return nil, feddemadevv1alpha1.MirrorUnsupported, fmt.Sprintf("Volume %q does not support ReadWriteMany", source.Name), nil
	}
	if source.Spec.VolumeMode != nil && *source.Spec.VolumeMode != corev1.PersistentVolumeFilesystem {
		return nil, feddemadevv1alpha1.MirrorUnsupported, fmt.Sprintf("Volume %q is not a filesystem volume", source.Name), nil
	}
	return source, "", "", nil
}

// reconcileMirror creates the claim and volume that mirror source into mirror.Namespace
// and records the result in mirror.
func (r *mediaLibraryReconcile) reconcileMirror(source *corev1.PersistentVolume, mirror *feddemadevv1alpha1.MediaLibraryMirror) error {
	setPhase := func(phase feddemadevv1alpha1.MediaLibraryMirrorPhase, format string, args ...any) {
		mirror.Phase = phase
		mirror.Message = fmt.Sprintf(format, args...)
	}

	namespace := &corev1.Namespace{}
	if err := r.Get(r.ctx, client.ObjectKey{Name: mirror.Namespace}, namespace); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("unable to fetch namespace %q: %w", mirror.Namespace, err)
	} else if err != nil || !namespace.DeletionTimestamp.IsZero() {
		setPhase(feddemadevv1alpha1.MirrorNamespaceNotFound, "Namespace %q does not exist", mirror.Namespace)
		return r.deleteStaleMirrorVolume(mirror.VolumeName, "")
	}

	volumeSource, err := mirrorVolumeSource(source, mirror.VolumeName, &r.object)
	if err != nil {
		setPhase(feddemadevv1alpha1.MirrorUnsupported, "%s", err.Error())
		return nil
	}

	claim := &corev1.PersistentVolumeClaim{}
	claimKey := client.ObjectKey{Namespace: mirror.Namespace, Name: mirror.ClaimName}
	err = r.reader().Get(r.ctx, claimKey, claim)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.deleteStaleMirrorVolume(mirror.VolumeName, ""); err != nil {
			return err
		}
		claim = r.newMirrorClaim(source, mirror)
		if err := r.Create(r.ctx, claim); err != nil {
			if apierrors.IsAlreadyExists(err) {
				setPhase(feddemadevv1alpha1.MirrorConflict, "Claim %q already exists", mirror.ClaimName)
				return nil
			}
			return fmt.Errorf("unable to create mirror claim %s: %w", claimKey, err)
		}
		logResourceOperation(r.log, "PersistentVolumeClaim", claim, controllerutil.OperationResultCreated)
	case err != nil:
		return fmt.Errorf("unable to fetch mirror claim %s: %w", claimKey, err)
	case !isMirrorOf(claim, &r.object):
		setPhase(feddemadevv1alpha1.MirrorConflict, "Claim %q exists and is not a mirror of this MediaLibrary", mirror.ClaimName)
		return nil
	}

	volume := &corev1.PersistentVolume{}
	err = r.reader().Get(r.ctx, client.ObjectKey{Name: mirror.VolumeName}, volume)
	switch {
	case apierrors.IsNotFound(err):
		volume = r.newMirrorVolume(source, volumeSource, mirror)
		if err := r.Create(r.ctx, volume); err != nil {
			if apierrors.IsAlreadyExists(err) {
				setPhase(feddemadevv1alpha1.MirrorConflict, "Volume %q already exists", mirror.VolumeName)
				return nil
			}
			return fmt.Errorf("unable to create mirror volume %q: %w", mirror.VolumeName, err)
		}
		logResourceOperation(r.log, "PersistentVolume", volume, controllerutil.OperationResultCreated)
	case err != nil:
		return fmt.Errorf("unable to fetch mirror volume %q: %w", mirror.VolumeName, err)
	case !isMirrorOf(volume, &r.object):
		setPhase(feddemadevv1alpha1.MirrorConflict, "Volume %q exists and is not a mirror of this MediaLibrary", mirror.VolumeName)
		return nil
	default:
		if err := r.deleteStaleMirrorVolume(mirror.VolumeName, claim.UID); err != nil {
			return err
		}
	}

	if claim.Status.Phase == corev1.ClaimBound {
		setPhase(feddemadevv1alpha1.MirrorBound, "Claim %q is bound", claim.Name)
		return nil
	}
	setPhase(feddemadevv1alpha1.MirrorPending, "Waiting for claim %q to bind", claim.Name)
	return nil
}

// deleteStaleMirrorVolume deletes a mirror volume that was bound to a claim other than
// claimUID, for example after its namespace was recreated. Mirrors retain their data.
func (r *mediaLibraryReconcile) deleteStaleMirrorVolume(name string, claimUID types.UID) error {
	volume := &corev1.PersistentVolume{}
	if err := r.reader().Get(r.ctx, client.ObjectKey{Name: name}, volume); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to fetch mirror volume %q: %w", name, err)
	}
	ref := volume.Spec.ClaimRef
	if !isMirrorOf(volume, &r.object) || !volume.DeletionTimestamp.IsZero() ||
		ref == nil || ref.UID == "" || ref.UID == claimUID {
		return nil
	}
	if err := r.Delete(r.ctx, volume); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("unable to delete stale mirror volume %q: %w", name, err)
	}
	logResourceOperation(r.log, "PersistentVolume", volume, "deleted")
	return nil
}

func (r *mediaLibraryReconcile) newMirrorClaim(source *corev1.PersistentVolume, mirror *feddemadevv1alpha1.MediaLibraryMirror) *corev1.PersistentVolumeClaim {
	claim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: mirror.ClaimName, Namespace: mirror.Namespace},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceStorage: source.Spec.Capacity[corev1.ResourceStorage],
			}},
			StorageClassName: new(""),
			VolumeMode:       new(corev1.PersistentVolumeFilesystem),
			VolumeName:       mirror.VolumeName,
		},
	}
	mirrorMetadata(claim, &r.object, mirror.Namespace)
	return claim
}

func (r *mediaLibraryReconcile) newMirrorVolume(source *corev1.PersistentVolume, volumeSource corev1.PersistentVolumeSource, mirror *feddemadevv1alpha1.MediaLibraryMirror) *corev1.PersistentVolume {
	volume := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: mirror.VolumeName},
		Spec: corev1.PersistentVolumeSpec{
			Capacity:                      source.Spec.Capacity.DeepCopy(),
			PersistentVolumeSource:        volumeSource,
			AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			StorageClassName:              "",
			MountOptions:                  slices.Clone(source.Spec.MountOptions),
			VolumeMode:                    new(corev1.PersistentVolumeFilesystem),
			NodeAffinity:                  source.Spec.NodeAffinity.DeepCopy(),
			ClaimRef: &corev1.ObjectReference{
				APIVersion: "v1",
				Kind:       "PersistentVolumeClaim",
				Namespace:  mirror.Namespace,
				Name:       mirror.ClaimName,
			},
		},
	}
	mirrorMetadata(volume, &r.object, mirror.Namespace)
	return volume
}

func (r *mediaLibraryReconcile) updateMirrorStatus(mirrors []feddemadevv1alpha1.MediaLibraryMirror) error {
	conditions := slices.Clone(r.object.Status.Conditions)
	if len(mirrors) == 0 {
		mirrors = nil
		meta.RemoveStatusCondition(&conditions, typeMirrorsReady)
	} else {
		condition := metav1.Condition{
			Type:               typeMirrorsReady,
			Status:             metav1.ConditionTrue,
			Reason:             string(feddemadevv1alpha1.MirrorBound),
			Message:            "All mirror claims are bound",
			ObservedGeneration: r.object.Generation,
		}
		for _, mirror := range mirrors {
			if mirror.Phase != feddemadevv1alpha1.MirrorBound {
				condition.Status = metav1.ConditionFalse
				condition.Reason = string(mirror.Phase)
				condition.Message = fmt.Sprintf("Mirror in namespace %q: %s", mirror.Namespace, mirror.Message)
				break
			}
		}
		meta.SetStatusCondition(&conditions, condition)
	}

	if equality.Semantic.DeepEqual(mirrors, r.object.Status.Mirrors) &&
		equality.Semantic.DeepEqual(conditions, r.object.Status.Conditions) {
		return nil
	}
	r.object.Status.Mirrors = mirrors
	r.object.Status.Conditions = conditions
	return r.updateStatus()
}
