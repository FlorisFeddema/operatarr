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

	feddemadevv1alpha1 "github.com/FlorisFeddema/operatarr/api/v1alpha1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	testSonarrImage = "sonarr:test"
	testGatewayName = "test-gateway"
)

var _ = Describe("Sonarr HTTP route validation", func() {
	DescribeTable("validates the hostname against whether routing is enabled",
		func(enabled bool, hostname string, valid bool) {
			ctx := context.Background()
			sonarr := &feddemadevv1alpha1.Sonarr{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "sonarr-validation-",
					Namespace:    defaultNamespace,
				},
				Spec: feddemadevv1alpha1.SonarrSpec{
					PodSpec: feddemadevv1alpha1.SonarrPodTemplateSpec{
						Image: testSonarrImage,
						ConfigVolumeSpec: &feddemadevv1alpha1.ConfigVolumeSpec{
							Size: resource.MustParse("1Gi"),
						},
					},
					HttpRouteSpec: feddemadevv1alpha1.SonarrHttpRouteSpec{
						Enabled:   enabled,
						Hostname:  hostname,
						ParentRef: gatewayv1.ParentReference{Name: testGatewayName},
					},
					MediaLibraryRef: corev1.ObjectReference{
						Kind: mediaLibraryKind,
						Name: "test-library",
					},
				},
			}

			err := k8sClient.Create(ctx, sonarr)
			if err == nil {
				DeferCleanup(func() {
					Expect(k8sClient.Delete(ctx, sonarr)).To(Succeed())
				})
			}
			if valid {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(apierrors.IsInvalid(err)).To(BeTrue())
				Expect(err).To(MatchError(ContainSubstring("hostname must be set if httpRouteSpec.enabled is true")))
			}
		},
		Entry("accepts an enabled route with a hostname", true, "sonarr.example.com", true),
		Entry("rejects an enabled route without a hostname", true, "", false),
		Entry("accepts a disabled route without a hostname", false, "", true),
		Entry("accepts a disabled route with a hostname", false, "sonarr.example.com", true),
	)
})

var _ = Describe("Sonarr MediaLibrary watch mapping", func() {
	It("enqueues Sonarr resources that reference the changed MediaLibrary", func() {
		ctx := context.Background()
		mediaLibrary := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: "watched-library", Namespace: defaultNamespace},
		}

		createSonarr := func(name, libraryName string) *feddemadevv1alpha1.Sonarr {
			sonarr := &feddemadevv1alpha1.Sonarr{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: defaultNamespace},
				Spec: feddemadevv1alpha1.SonarrSpec{
					PodSpec: feddemadevv1alpha1.SonarrPodTemplateSpec{
						Image: testSonarrImage,
						ConfigVolumeSpec: &feddemadevv1alpha1.ConfigVolumeSpec{
							Size: resource.MustParse("1Gi"),
						},
					},
					HttpRouteSpec: feddemadevv1alpha1.SonarrHttpRouteSpec{
						Enabled:   false,
						ParentRef: gatewayv1.ParentReference{Name: testGatewayName},
					},
					MediaLibraryRef: corev1.ObjectReference{
						Kind:      mediaLibraryKind,
						Name:      libraryName,
						Namespace: defaultNamespace,
					},
				},
			}
			Expect(k8sClient.Create(ctx, sonarr)).To(Succeed())
			DeferCleanup(func() {
				Expect(k8sClient.Delete(ctx, sonarr)).To(Succeed())
			})
			return sonarr
		}

		referencedSonarr := createSonarr("sonarr-references-watched-library", mediaLibrary.Name)
		createSonarr("sonarr-references-another-library", "another-library")

		reconciler := &SonarrReconciler{Client: k8sClient}
		requests := reconciler.mapMediaLibraryToSonarrs(ctx, mediaLibrary)
		Expect(requests).To(ConsistOf(reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(referencedSonarr),
		}))
	})
})

var _ = Describe("Sonarr dependency reconciliation", func() {
	ctx := context.Background()

	newSonarr := func(name, mediaLibraryName string, routeEnabled bool) *feddemadevv1alpha1.Sonarr {
		return &feddemadevv1alpha1.Sonarr{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.SonarrSpec{
				PodSpec: feddemadevv1alpha1.SonarrPodTemplateSpec{
					Image: testSonarrImage,
					ConfigVolumeSpec: &feddemadevv1alpha1.ConfigVolumeSpec{
						Size: resource.MustParse("1Gi"),
					},
				},
				HttpRouteSpec: feddemadevv1alpha1.SonarrHttpRouteSpec{
					Enabled:   routeEnabled,
					Hostname:  "sonarr.example.com",
					ParentRef: gatewayv1.ParentReference{Name: testGatewayName},
				},
				MediaLibraryRef: corev1.ObjectReference{
					Kind: mediaLibraryKind,
					Name: mediaLibraryName,
				},
			},
		}
	}

	It("records an unavailable condition and retries when the MediaLibrary is missing", func() {
		sonarr := newSonarr("sonarr-missing-library", "missing-library", false)
		Expect(k8sClient.Create(ctx, sonarr)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, sonarr)).To(Succeed()) })

		reconciler := &SonarrReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(sonarr)}
		_, err := reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).To(MatchError(ContainSubstring("unable to get MediaLibrary from reference")))

		updated := &feddemadevv1alpha1.Sonarr{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sonarr), updated)).To(Succeed())
		condition := getAvailableCondition(updated.Status.Conditions)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal("MediaLibraryUnavailable"))
		Expect(condition.Message).To(ContainSubstring("not found"))
	})

	createMediaPVC := func(name string) *corev1.PersistentVolumeClaim {
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: defaultNamespace},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("1Gi"),
				}},
			},
		}
		Expect(k8sClient.Create(ctx, pvc)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, pvc)).To(Succeed()) })
		return pvc
	}

	It("continues reconciling Sonarr resources when Gateway API is unavailable", func() {
		const libraryName = "sonarr-gateway-library"
		pvc := createMediaPVC("sonarr-gateway-pvc")
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: libraryName, Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.MediaLibrarySpec{
				Access: testMediaLibraryAccess,
				PVC:    feddemadevv1alpha1.MediaLibraryPVC{Size: resource.MustParse("1Gi")},
			},
		}
		Expect(k8sClient.Create(ctx, library)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(library), library)).To(Succeed())
		library.Status = feddemadevv1alpha1.MediaLibraryStatus{
			EffectivePVC: &pvc.Name,
			Initialized:  true,
		}
		Expect(k8sClient.Status().Update(ctx, library)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(library), library)).To(Succeed())
		Expect(library.Status.Initialized).To(BeTrue())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, library)).To(Succeed()) })

		sonarr := newSonarr("sonarr-without-gateway-api", libraryName, true)
		Expect(k8sClient.Create(ctx, sonarr)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, sonarr)).To(Succeed()) })

		reconciler := &SonarrReconciler{
			Client:              k8sClient,
			Scheme:              k8sClient.Scheme(),
			GatewayAPIAvailable: false,
		}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(sonarr)}
		_, err := reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())

		service := &corev1.Service{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sonarr), service)).To(Succeed())
		statefulSet := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sonarr), statefulSet)).To(Succeed())
		podSecurity := statefulSet.Spec.Template.Spec.SecurityContext
		Expect(podSecurity.FSGroup).To(HaveValue(Equal(testMediaLibraryAccess.SharedGroupID)))
		Expect(podSecurity.RunAsGroup).To(HaveValue(Equal(int64(5000))))

		updated := &feddemadevv1alpha1.Sonarr{}
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sonarr), updated)).To(Succeed())
		condition := getAvailableCondition(updated.Status.Conditions)
		Expect(condition).NotTo(BeNil())
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		resourceVersion := updated.ResourceVersion

		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(sonarr), updated)).To(Succeed())
		Expect(updated.ResourceVersion).To(Equal(resourceVersion))
	})

	It("mounts an existing group-access claim without changing its ownership or Sonarr's identity", func() {
		const libraryName = "shared-sonarr-library"
		pvc := createMediaPVC("shared-sonarr-pvc")
		library := &feddemadevv1alpha1.MediaLibrary{
			ObjectMeta: metav1.ObjectMeta{Name: libraryName, Namespace: defaultNamespace},
			Spec: feddemadevv1alpha1.MediaLibrarySpec{
				PVC:    feddemadevv1alpha1.MediaLibraryPVC{PVCName: &pvc.Name},
				Access: testMediaLibraryAccess,
			},
		}
		Expect(k8sClient.Create(ctx, library)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, library)).To(Succeed()) })
		library.Status = feddemadevv1alpha1.MediaLibraryStatus{Initialized: true, EffectivePVC: &pvc.Name}
		Expect(k8sClient.Status().Update(ctx, library)).To(Succeed())

		sonarr := newSonarr("sonarr-with-shared-group", libraryName, false)
		sonarr.Spec.PodSpec.SecurityContext = &corev1.PodSecurityContext{
			RunAsUser:  new(int64(5200)),
			RunAsGroup: new(int64(5300)),
		}
		Expect(k8sClient.Create(ctx, sonarr)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, sonarr)).To(Succeed()) })
		reconciler := &SonarrReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(sonarr)}
		for range 2 {
			_, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
		}
		statefulSet := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, request.NamespacedName, statefulSet)).To(Succeed())
		pod := statefulSet.Spec.Template.Spec
		Expect(pod.Volumes).To(ContainElement(corev1.Volume{
			Name: sonarrMediaVolumeName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvc.Name},
			},
		}))
		Expect(pod.SecurityContext.RunAsUser).To(HaveValue(Equal(int64(5200))))
		Expect(pod.SecurityContext.RunAsGroup).To(HaveValue(Equal(int64(5300))))
		Expect(pod.SecurityContext.SupplementalGroups).To(Equal([]int64{5100}))
		Expect(pod.SecurityContext.FSGroup).To(BeNil())
	})
})
