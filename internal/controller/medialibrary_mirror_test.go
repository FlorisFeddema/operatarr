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
	"maps"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	feddemadevv1alpha1 "github.com/FlorisFeddema/operatarr/api/v1alpha1"
)

const (
	testNFSServer = "nfs.example.com"
	testNFSShare  = "/exports"
)

func nfsCSISource(attributes map[string]string) *corev1.PersistentVolume {
	return &corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{
		CSI: &corev1.CSIPersistentVolumeSource{Driver: nfsCSIDriver, VolumeHandle: "nfs.example.com#" + testNFSShare + "#media##", VolumeAttributes: attributes},
	}}}
}

func TestMirrorVolumeSource(t *testing.T) {
	library := &feddemadevv1alpha1.MediaLibrary{}
	csiSource := nfsCSISource(map[string]string{nfsServerAttribute: testNFSServer, nfsShareAttribute: testNFSShare, nfsSubDirAttribute: "shows"})
	source, err := mirrorVolumeSource(csiSource, testMirrorName, library)
	if err != nil || source.CSI == nil {
		t.Fatalf("expected an NFS CSI mirror, got %v", err)
	}
	if source.CSI.VolumeHandle != testMirrorName || source.CSI.VolumeAttributes[nfsSubDirAttribute] != "shows" ||
		csiSource.Spec.CSI.VolumeHandle == testMirrorName {
		t.Fatalf("expected a unique handle with copied attributes and an unchanged source, got %#v", source.CSI)
	}

	for name, test := range map[string]struct {
		volume *corev1.PersistentVolume
		reason string
	}{
		"missing NFS share":   {nfsCSISource(map[string]string{nfsServerAttribute: testNFSServer}), "server and share"},
		"templated subdir":    {nfsCSISource(map[string]string{nfsServerAttribute: "s", nfsShareAttribute: "/e", "subDir": "${pvc.metadata.name}"}), "template"},
		"Rook RBD driver":     {cephFSSource("rook-ceph.rbd.csi.ceph.com", nil, nil), "does not support mirrors"},
		"unknown CSI driver":  {&corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "ebs.csi.aws.com"}}}}, "ebs.csi.aws.com"},
		"in-tree NFS":         {&corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{NFS: &corev1.NFSVolumeSource{Server: testNFSServer, Path: testNFSShare}}}}, "only CSI volumes"},
		"non-shared hostPath": {&corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/data"}}}}, "only CSI volumes"},
	} {
		if _, err := mirrorVolumeSource(test.volume, testMirrorName, library); err == nil || !strings.Contains(err.Error(), test.reason) {
			t.Errorf("%s: expected error containing %q, got %v", name, test.reason, err)
		}
	}
}

const (
	testRookCephFSDriver = "rook-ceph." + cephFSCSIDriver
	testMirrorName       = "mirror"
	testCephFSName       = "media-fs"
	testCephFSUserSecret = "media-cephfs-user"
	testRookNamespace    = "rook-ceph"
)

func cephFSSource(driver string, attributes map[string]string, secret *corev1.SecretReference) *corev1.PersistentVolume {
	return &corev1.PersistentVolume{Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{
		CSI: &corev1.CSIPersistentVolumeSource{
			Driver: driver, VolumeHandle: "0001-0009-rook-ceph-0000000000000001-uuid",
			VolumeAttributes: attributes, NodeStageSecretRef: secret,
		},
	}}}
}

func dynamicCephFSAttributes() map[string]string {
	return map[string]string{
		cephFSClusterIDAttribute: testRookNamespace, cephFSFsNameAttribute: testCephFSName, "pool": "media-fs-replicated",
		cephFSSubvolumePathAttribute: "/volumes/csi/csi-vol-1/uuid", "subvolumeName": "csi-vol-1",
		"mounter": "kernel", "storage.kubernetes.io/csiProvisionerIdentity": "provisioner",
	}
}

func TestMirrorCephFSVolume(t *testing.T) {
	rookNodeSecret := &corev1.SecretReference{Name: "rook-csi-cephfs-node", Namespace: testRookNamespace}
	userSecret := &corev1.SecretReference{Name: testCephFSUserSecret, Namespace: testRookNamespace}

	library := &feddemadevv1alpha1.MediaLibrary{Spec: feddemadevv1alpha1.MediaLibrarySpec{MirrorNodeStageSecretRef: userSecret}}
	source, err := mirrorVolumeSource(cephFSSource(testRookCephFSDriver, dynamicCephFSAttributes(), rookNodeSecret), testMirrorName, library)
	if err != nil {
		t.Fatalf("expected a Rook CephFS mirror, got %v", err)
	}
	want := map[string]string{
		cephFSStaticVolumeAttribute: cephFSTrue, cephFSRootPathAttribute: "/volumes/csi/csi-vol-1/uuid",
		cephFSClusterIDAttribute: testRookNamespace, cephFSFsNameAttribute: testCephFSName, "mounter": "kernel",
	}
	if source.CSI.Driver != testRookCephFSDriver || source.CSI.VolumeHandle != testMirrorName ||
		*source.CSI.NodeStageSecretRef != *userSecret || !maps.Equal(source.CSI.VolumeAttributes, want) {
		t.Fatalf("expected a static mirror of the subvolume with the override Secret, got %#v", source.CSI)
	}

	source, err = mirrorVolumeSource(cephFSSource(cephFSCSIDriver, dynamicCephFSAttributes(), rookNodeSecret), testMirrorName, &feddemadevv1alpha1.MediaLibrary{})
	if err != nil || *source.CSI.NodeStageSecretRef != *rookNodeSecret {
		t.Fatalf("expected the source's node stage Secret by default, got %#v, %v", source, err)
	}

	static := map[string]string{
		cephFSStaticVolumeAttribute: cephFSTrue, cephFSRootPathAttribute: "/volumes/media",
		cephFSClusterIDAttribute: "ceph", cephFSFsNameAttribute: testCephFSName,
	}
	source, err = mirrorVolumeSource(cephFSSource(cephFSCSIDriver, static, userSecret), testMirrorName, &feddemadevv1alpha1.MediaLibrary{})
	if err != nil || source.CSI.VolumeAttributes[cephFSRootPathAttribute] != "/volumes/media" {
		t.Fatalf("expected a static source's root path, got %#v, %v", source, err)
	}

	withAttribute := func(key, value string) map[string]string {
		attributes := dynamicCephFSAttributes()
		if value == "" {
			delete(attributes, key)
		} else {
			attributes[key] = value
		}
		return attributes
	}
	for name, test := range map[string]struct {
		volume *corev1.PersistentVolume
		reason string
	}{
		"encrypted":        {cephFSSource(cephFSCSIDriver, withAttribute(cephFSEncryptedAttribute, cephFSTrue), userSecret), "encrypted"},
		"snapshot-backed":  {cephFSSource(cephFSCSIDriver, withAttribute(cephFSBackingSnapshotAttribute, cephFSTrue), userSecret), "snapshot-backed"},
		"no subvolumePath": {cephFSSource(cephFSCSIDriver, withAttribute(cephFSSubvolumePathAttribute, ""), userSecret), "subvolumePath"},
		"no fsName":        {cephFSSource(cephFSCSIDriver, withAttribute(cephFSFsNameAttribute, ""), userSecret), "fsName"},
		"no Secret":        {cephFSSource(cephFSCSIDriver, dynamicCephFSAttributes(), nil), "mirrorNodeStageSecretRef"},
	} {
		if _, err := mirrorVolumeSource(test.volume, testMirrorName, &feddemadevv1alpha1.MediaLibrary{}); err == nil || !strings.Contains(err.Error(), test.reason) {
			t.Errorf("%s: expected error containing %q, got %v", name, test.reason, err)
		}
	}
}

func TestBoundedName(t *testing.T) {
	long := strings.Repeat("a", 300)
	name := boundedName(long)
	if len(name) != 253 || name == boundedName(long+"b") || boundedName("short") != "short" {
		t.Fatalf("expected unique names bounded to 253 characters, got %q", name)
	}
}

var _ = Describe("MediaLibrary mirrors", func() {
	ctx := context.Background()
	var reconciler *MediaLibraryReconciler

	BeforeEach(func() {
		reconciler = &MediaLibraryReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
	})

	createNamespace := func(name string) {
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})).To(Succeed())
	}

	// createBoundClaim creates a claim bound to a volume with the given source, as the
	// volume controller would; envtest does not bind claims.
	createBoundClaim := func(name string, source corev1.PersistentVolumeSource) *corev1.PersistentVolumeClaim {
		claim := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: defaultNamespace},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
				StorageClassName: new(""),
				VolumeName:       name + "-volume",
			},
		}
		Expect(k8sClient.Create(ctx, claim)).To(Succeed())
		volume := &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-volume"},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
				AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				PersistentVolumeSource:        source,
				MountOptions:                  []string{"nfsvers=4.1"},
				ClaimRef:                      &corev1.ObjectReference{Namespace: claim.Namespace, Name: claim.Name, UID: claim.UID},
			},
		}
		Expect(k8sClient.Create(ctx, volume)).To(Succeed())
		claim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())
		return claim
	}

	nfsCSI := func(share string) corev1.PersistentVolumeSource {
		return corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{
			Driver:           nfsCSIDriver,
			VolumeHandle:     "nfs.example.com#" + testNFSShare + "#" + share + "##",
			VolumeAttributes: map[string]string{nfsServerAttribute: testNFSServer, nfsShareAttribute: testNFSShare, nfsSubDirAttribute: share},
		}}
	}

	createLibrary := func(name, claimName string, allowed ...string) *feddemadevv1alpha1.MediaLibrary {
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.MediaLibrarySpec{
				AllowedNamespaces: allowed,
				Access:            testMediaLibraryAccess,
				PVC:               feddemadevv1alpha1.MediaLibraryPVC{PVCName: &claimName},
			},
		}
		Expect(k8sClient.Create(ctx, library)).To(Succeed())
		return library
	}

	reconcileLibrary := func(library *feddemadevv1alpha1.MediaLibrary) (reconcile.Result, error) {
		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(library)})
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(library), library)).To(Succeed())
		return result, err
	}

	mirrorStatus := func(library *feddemadevv1alpha1.MediaLibrary, namespace string) feddemadevv1alpha1.MediaLibraryMirror {
		for _, mirror := range library.Status.Mirrors {
			if mirror.Namespace == namespace {
				return mirror
			}
		}
		Fail("no mirror status for namespace " + namespace)
		return feddemadevv1alpha1.MediaLibraryMirror{}
	}

	It("mirrors an NFS CSI library into allowed namespaces and lets Sonarr mount it", func() {
		createNamespace("mirror-consumer")
		claim := createBoundClaim("mirror-source", nfsCSI("shows"))
		library := createLibrary("mirror-library", claim.Name, "mirror-consumer", "mirror-missing", defaultNamespace)
		for range 2 {
			_, err := reconcileLibrary(library)
			Expect(err).NotTo(HaveOccurred())
		}

		claimName := mirrorClaimName(library)
		volumeName := mirrorVolumeName(library, "mirror-consumer")
		Expect(library.Status.Mirrors).To(HaveLen(2), "the library's own namespace needs no mirror")
		Expect(mirrorStatus(library, "mirror-consumer").Phase).To(Equal(feddemadevv1alpha1.MirrorPending))
		Expect(mirrorStatus(library, "mirror-missing").Phase).To(Equal(feddemadevv1alpha1.MirrorNamespaceNotFound))
		Expect(meta.IsStatusConditionFalse(library.Status.Conditions, typeMirrorsReady)).To(BeTrue())

		mirrorClaim := &corev1.PersistentVolumeClaim{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: "mirror-consumer", Name: claimName}, mirrorClaim)).To(Succeed())
		Expect(mirrorClaim.Labels).To(HaveKeyWithValue(mirrorLibraryUIDLabel, string(library.UID)))
		Expect(mirrorClaim.Spec.VolumeName).To(Equal(volumeName))
		Expect(mirrorClaim.Spec.StorageClassName).To(HaveValue(BeEmpty()))

		volume := &corev1.PersistentVolume{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: volumeName}, volume)).To(Succeed())
		Expect(volume.Spec.PersistentVolumeReclaimPolicy).To(Equal(corev1.PersistentVolumeReclaimRetain))
		Expect(volume.Spec.ClaimRef.Namespace).To(Equal("mirror-consumer"))
		Expect(volume.Spec.ClaimRef.Name).To(Equal(claimName))
		Expect(volume.Spec.CSI.VolumeHandle).To(Equal(volumeName))
		Expect(volume.Spec.CSI.VolumeAttributes).To(HaveKeyWithValue(nfsSubDirAttribute, "shows"))
		Expect(volume.Spec.MountOptions).To(Equal([]string{"nfsvers=4.1"}))

		By("reporting the mirror as bound once its claim binds")
		mirrorClaim.Status.Phase = corev1.ClaimBound
		Expect(k8sClient.Status().Update(ctx, mirrorClaim)).To(Succeed())
		_, err := reconcileLibrary(library)
		Expect(err).NotTo(HaveOccurred())
		Expect(mirrorStatus(library, "mirror-consumer").Phase).To(Equal(feddemadevv1alpha1.MirrorBound))

		By("leaving existing mirrors untouched on later reconciles")
		claimVersion, volumeVersion := mirrorClaim.ResourceVersion, volume.ResourceVersion
		_, err = reconcileLibrary(library)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(mirrorClaim), mirrorClaim)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(volume), volume)).To(Succeed())
		Expect(mirrorClaim.ResourceVersion).To(Equal(claimVersion))
		Expect(volume.ResourceVersion).To(Equal(volumeVersion))

		By("mounting the mirror claim from Sonarr in the allowed namespace")
		sonarr := &feddemadevv1alpha1.Sonarr{
			ObjectMeta: metav1.ObjectMeta{Name: "mirror-sonarr", Namespace: "mirror-consumer"},
			Spec: feddemadevv1alpha1.SonarrSpec{
				PodSpec: feddemadevv1alpha1.SonarrPodTemplateSpec{
					Image:            testSonarrImage,
					ConfigVolumeSpec: &feddemadevv1alpha1.ConfigVolumeSpec{Size: resource.MustParse("1Gi")},
				},
				MediaLibraryRef: corev1.ObjectReference{Kind: mediaLibraryKind, Name: library.Name, Namespace: defaultNamespace},
				HttpRouteSpec:   feddemadevv1alpha1.SonarrHttpRouteSpec{ParentRef: gatewayv1.ParentReference{Name: testGatewayName}},
			},
		}
		Expect(k8sClient.Create(ctx, sonarr)).To(Succeed())
		sonarrReconciler := &SonarrReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		for range 2 {
			_, err := sonarrReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(sonarr)})
			Expect(err).NotTo(HaveOccurred())
		}
		statefulSet := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sonarr), statefulSet)).To(Succeed())
		Expect(statefulSet.Spec.Template.Spec.Volumes).To(ContainElement(corev1.Volume{
			Name:         sonarrMediaVolumeName,
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claimName}},
		}))
		Expect(statefulSet.Spec.Template.Spec.SecurityContext.FSGroup).To(BeNil())
		Expect(statefulSet.Spec.Template.Spec.SecurityContext.SupplementalGroups).To(Equal([]int64{5100}))

		By("removing the mirror claim, then its volume, when the namespace is no longer allowed")
		library.Spec.AllowedNamespaces = []string{"mirror-missing"}
		Expect(k8sClient.Update(ctx, library)).To(Succeed())
		_, err = reconcileLibrary(library)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(mirrorClaim), mirrorClaim)).To(Succeed())
		Expect(mirrorClaim.DeletionTimestamp).NotTo(BeNil(), "claim protection keeps the claim while consumers use it")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(volume), volume)).To(Succeed())
		Expect(volume.DeletionTimestamp).To(BeNil(), "the volume stays until its claim is gone")
		Expect(library.Status.Mirrors).To(HaveLen(1))

		mirrorClaim.Finalizers = nil
		Expect(k8sClient.Update(ctx, mirrorClaim)).To(Succeed())
		_, err = reconcileLibrary(library)
		Expect(err).NotTo(HaveOccurred())
		err = k8sClient.Get(ctx, client.ObjectKeyFromObject(volume), volume)
		Expect(apierrors.IsNotFound(err) || volume.DeletionTimestamp != nil).To(BeTrue())
	})

	It("refuses Sonarr references from namespaces the library does not allow", func() {
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: "private-library", Namespace: defaultNamespace},
			Spec:       feddemadevv1alpha1.MediaLibrarySpec{AllowedNamespaces: []string{"other"}},
		}
		_, err := resolveMediaClaim(ctx, k8sClient, library, "intruder")
		Expect(err).To(MatchError(ContainSubstring(`does not allow namespace "intruder"`)))

		library.Spec.AllowedNamespaces = []string{"intruder"}
		library.Status.Mirrors = []feddemadevv1alpha1.MediaLibraryMirror{{Namespace: "intruder", Phase: feddemadevv1alpha1.MirrorPending, Message: "waiting"}}
		_, err = resolveMediaClaim(ctx, k8sClient, library, "intruder")
		Expect(err).To(MatchError(ContainSubstring("is Pending: waiting")))
	})

	It("reports conflicts and unsupported backends without creating mirrors", func() {
		createNamespace("mirror-conflict")
		claim := createBoundClaim("conflict-source", nfsCSI("conflict"))
		library := createLibrary("conflict-library", claim.Name, "mirror-conflict")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(library), library)).To(Succeed())
		occupied := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: mirrorClaimName(library), Namespace: "mirror-conflict"},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
			},
		}
		Expect(k8sClient.Create(ctx, occupied)).To(Succeed())
		for range 2 {
			_, err := reconcileLibrary(library)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(mirrorStatus(library, "mirror-conflict").Phase).To(Equal(feddemadevv1alpha1.MirrorConflict))
		err := k8sClient.Get(ctx, client.ObjectKey{Name: mirrorVolumeName(library, "mirror-conflict")}, &corev1.PersistentVolume{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue())

		rbdClaim := createBoundClaim("rbd-source", corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{
			Driver: "rook-ceph.rbd.csi.ceph.com", VolumeHandle: "0001-rbd",
		}})
		rbdLibrary := createLibrary("rbd-library", rbdClaim.Name, "mirror-conflict")
		for range 2 {
			_, err := reconcileLibrary(rbdLibrary)
			Expect(err).NotTo(HaveOccurred())
		}
		mirror := mirrorStatus(rbdLibrary, "mirror-conflict")
		Expect(mirror.Phase).To(Equal(feddemadevv1alpha1.MirrorUnsupported))
		Expect(mirror.Message).To(ContainSubstring(`CSI driver "rook-ceph.rbd.csi.ceph.com" does not support mirrors`))
		err = k8sClient.Get(ctx, client.ObjectKey{Namespace: "mirror-conflict", Name: mirrorClaimName(rbdLibrary)}, &corev1.PersistentVolumeClaim{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})

	It("mirrors a Rook CephFS volume as a static volume with the override Secret", func() {
		createNamespace("mirror-cephfs")
		claim := createBoundClaim("cephfs-source", corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{
			Driver:             testRookCephFSDriver,
			VolumeHandle:       "0001-0009-rook-ceph-0000000000000001-uuid",
			VolumeAttributes:   dynamicCephFSAttributes(),
			NodeStageSecretRef: &corev1.SecretReference{Name: "rook-csi-cephfs-node", Namespace: testRookNamespace},
		}})
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: "cephfs-library", Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.MediaLibrarySpec{
				AllowedNamespaces:        []string{"mirror-cephfs"},
				MirrorNodeStageSecretRef: &corev1.SecretReference{Name: testCephFSUserSecret, Namespace: testRookNamespace},
				Access:                   testMediaLibraryAccess,
				PVC:                      feddemadevv1alpha1.MediaLibraryPVC{PVCName: &claim.Name},
			},
		}
		Expect(k8sClient.Create(ctx, library)).To(Succeed())
		for range 2 {
			_, err := reconcileLibrary(library)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(mirrorStatus(library, "mirror-cephfs").Phase).To(Equal(feddemadevv1alpha1.MirrorPending))

		volume := &corev1.PersistentVolume{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: mirrorVolumeName(library, "mirror-cephfs")}, volume)).To(Succeed())
		Expect(volume.Spec.CSI.Driver).To(Equal(testRookCephFSDriver))
		Expect(volume.Spec.CSI.VolumeHandle).To(Equal(volume.Name))
		Expect(volume.Spec.CSI.VolumeAttributes).To(HaveKeyWithValue(cephFSStaticVolumeAttribute, cephFSTrue))
		Expect(volume.Spec.CSI.VolumeAttributes).To(HaveKeyWithValue(cephFSRootPathAttribute, "/volumes/csi/csi-vol-1/uuid"))
		Expect(volume.Spec.CSI.NodeStageSecretRef).To(Equal(&corev1.SecretReference{Name: testCephFSUserSecret, Namespace: testRookNamespace}))
	})

	It("removes mirrors before releasing the library finalizer", func() {
		createNamespace("mirror-deletion")
		claim := createBoundClaim("deletion-source", nfsCSI("deletion"))
		library := createLibrary("deletion-library", claim.Name, "mirror-deletion")
		for range 2 {
			_, err := reconcileLibrary(library)
			Expect(err).NotTo(HaveOccurred())
		}
		mirrorClaim := &corev1.PersistentVolumeClaim{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: "mirror-deletion", Name: mirrorClaimName(library)}, mirrorClaim)).To(Succeed())

		Expect(k8sClient.Delete(ctx, library)).To(Succeed())
		result, err := reconcileLibrary(library)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeNumerically(">", 0))
		Expect(library.Finalizers).To(ContainElement(finalizerName), "the finalizer stays while the mirror claim exists")

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(mirrorClaim), mirrorClaim)).To(Succeed())
		mirrorClaim.Finalizers = nil
		Expect(k8sClient.Update(ctx, mirrorClaim)).To(Succeed())
		volume := &corev1.PersistentVolume{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: mirrorVolumeName(library, "mirror-deletion")}, volume)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(library)})
		Expect(err).NotTo(HaveOccurred())

		// envtest has no controller to remove volume protection, so release it here.
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(volume), volume)).To(Succeed())
		Expect(volume.DeletionTimestamp).NotTo(BeNil())
		volume.Finalizers = nil
		Expect(k8sClient.Update(ctx, volume)).To(Succeed())
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(library)})
		Expect(err).NotTo(HaveOccurred())
		err = k8sClient.Get(ctx, client.ObjectKeyFromObject(library), library)
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
		source := &corev1.PersistentVolume{}
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: claim.Spec.VolumeName}, source)).To(Succeed())
		Expect(source.DeletionTimestamp).To(BeNil(), "the library's own volume is never deleted")
	})

	It("rejects duplicate allowed namespaces", func() {
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: "duplicate-namespaces", Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.MediaLibrarySpec{
				AllowedNamespaces: []string{"duplicated", "duplicated"},
				Access:            testMediaLibraryAccess,
				PVC:               feddemadevv1alpha1.MediaLibraryPVC{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, library))).To(BeTrue())
	})

	It("requires a complete mirror node stage Secret reference", func() {
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: "incomplete-secret-ref", Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.MediaLibrarySpec{
				MirrorNodeStageSecretRef: &corev1.SecretReference{Name: testCephFSUserSecret},
				Access:                   testMediaLibraryAccess,
				PVC:                      feddemadevv1alpha1.MediaLibraryPVC{Size: resource.MustParse("1Gi")},
			},
		}
		err := k8sClient.Create(ctx, library)
		Expect(apierrors.IsInvalid(err)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("name and namespace are required")))
	})
})
