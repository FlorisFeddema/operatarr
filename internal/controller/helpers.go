package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	feddemadevv1alpha1 "github.com/FlorisFeddema/operatarr/api/v1alpha1"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	finalizerName = "operatarr.feddema.dev/finalizer"

	mediaLibraryKind = "MediaLibrary"

	typeAvailable = "Available"
	typeDegraded  = "Degraded"
)

func mergeMap(left, right map[string]string) map[string]string {
	if left == nil {
		return right
	}
	maps.Copy(left, right)
	return left
}

// getMediaLibraryFromRef fetches the MediaLibrary object based on the provided reference
func getMediaLibraryFromRef(ctx context.Context, c client.Client, ref corev1.ObjectReference) (*feddemadevv1alpha1.MediaLibrary, error) {
	if ref.Kind != mediaLibraryKind {
		return nil, fmt.Errorf("unsupported media library reference kind %q", ref.Kind)
	}

	mediaLibrary := &feddemadevv1alpha1.MediaLibrary{}
	mediaLibraryKey := client.ObjectKey{
		Name:      ref.Name,
		Namespace: ref.Namespace,
	}
	if err := c.Get(ctx, mediaLibraryKey, mediaLibrary); err != nil {
		return nil, fmt.Errorf("unable to fetch MediaLibrary %s: %w", mediaLibraryKey, err)
	}
	return mediaLibrary, nil
}

func getMediaLibraryPVC(c client.Client, ctx context.Context, ml feddemadevv1alpha1.MediaLibrary) (*corev1.PersistentVolumeClaim, error) {
	if ml.Status.EffectivePVC == nil || *ml.Status.EffectivePVC == "" {
		return nil, errors.New("MediaLibrary has no effective PVC")
	}
	pvc := &corev1.PersistentVolumeClaim{}
	key := client.ObjectKey{Name: *ml.Status.EffectivePVC, Namespace: ml.Namespace}
	if err := c.Get(ctx, key, pvc); err != nil {
		return nil, fmt.Errorf("unable to get MediaLibrary PVC %s: %w", key, err)
	}
	return pvc, nil
}

// resolveMediaClaim returns the claim that gives workloads in namespace access to the
// library: the library's own claim, or the bound mirror claim in an allowed namespace.
func resolveMediaClaim(ctx context.Context, c client.Client, ml *feddemadevv1alpha1.MediaLibrary, namespace string) (*corev1.PersistentVolumeClaim, error) {
	if ml.Namespace == namespace {
		return getMediaLibraryPVC(c, ctx, *ml)
	}
	if !slices.Contains(ml.Spec.AllowedNamespaces, namespace) {
		return nil, fmt.Errorf("MediaLibrary %s/%s does not allow namespace %q", ml.Namespace, ml.Name, namespace)
	}
	index := slices.IndexFunc(ml.Status.Mirrors, func(m feddemadevv1alpha1.MediaLibraryMirror) bool {
		return m.Namespace == namespace
	})
	if index < 0 {
		return nil, fmt.Errorf("MediaLibrary %s/%s has no mirror in namespace %q yet", ml.Namespace, ml.Name, namespace)
	}
	mirror := ml.Status.Mirrors[index]
	if mirror.Phase != feddemadevv1alpha1.MirrorBound {
		return nil, fmt.Errorf("MediaLibrary %s/%s mirror in namespace %q is %s: %s", ml.Namespace, ml.Name, namespace, mirror.Phase, mirror.Message)
	}

	pvc := &corev1.PersistentVolumeClaim{}
	key := client.ObjectKey{Name: mirror.ClaimName, Namespace: namespace}
	if err := c.Get(ctx, key, pvc); err != nil {
		return nil, fmt.Errorf("unable to get MediaLibrary mirror claim %s: %w", key, err)
	}
	if !isMirrorOf(pvc, ml) {
		return nil, fmt.Errorf("claim %s is not a mirror of MediaLibrary %s/%s", key, ml.Namespace, ml.Name)
	}
	return pvc, nil
}

func logResourceOperation(log logr.Logger, kind string, object client.Object, result controllerutil.OperationResult) {
	if result != controllerutil.OperationResultNone {
		log.Info("Resource reconciled", "kind", kind, "resource", client.ObjectKeyFromObject(object), "operation", result)
	}
}

func labelsForResource(name string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       name,
		"app.kubernetes.io/managed-by": "operatarr",
	}
}

const defaultWorkloadID int64 = 5000

func getHeadlessServiceName(name string) string {
	return fmt.Sprintf("%s-headless", name)
}
