# Sonarr example

This example assumes the Operatarr CRDs and operator are installed and the
`media` namespace exists. Replace the example storage class, node, Secret,
and Gateway names with values from your cluster. The operator writes `status`.

This example references `media/tv-library` from the
[MediaLibrary examples](medialibrary.md). To use a library from another
namespace, set `mediaLibraryRef.namespace` to the library's namespace. The
library must list Sonarr's namespace in `spec.allowedNamespaces`, and Sonarr
then mounts the library's mirror claim in its own namespace.
Sonarr waits for the referenced library to report `status.initialized: true`
before reconciling its dependent resources.

```yaml
apiVersion: feddema.dev/v1alpha1
kind: Sonarr
metadata:
  name: sonarr
  namespace: media
spec:
  mediaLibraryRef:
    apiVersion: feddema.dev/v1alpha1
    kind: MediaLibrary
    name: tv-library
    namespace: media
  sonarrPodTemplateSpec:
    image: ghcr.io/home-operations/sonarr:latest
    imagePullPolicy: IfNotPresent
    imagePullSecrets:
      - name: media-registry
    resources:
      requests:
        cpu: 100m
        memory: 256Mi
      limits:
        cpu: 1
        memory: 1Gi
    configVolumeSpec:
      accessModes:
        - ReadWriteOnce
      resources: 5Gi
      StorageClassName: app-config
    securityContext:
      runAsUser: 5000
      runAsGroup: 5000
      seccompProfile:
        type: RuntimeDefault
    containerSecurityContext:
      allowPrivilegeEscalation: false
    nodeSelector:
      kubernetes.io/os: linux
    affinity:
      nodeAffinity:
        preferredDuringSchedulingIgnoredDuringExecution:
          - weight: 50
            preference:
              matchExpressions:
                - key: example.com/node-pool
                  operator: In
                  values:
                    - media
    tolerations:
      - key: dedicated
        operator: Equal
        value: media
        effect: NoSchedule
    topologySpreadConstraints:
      - maxSkew: 1
        topologyKey: kubernetes.io/hostname
        whenUnsatisfiable: ScheduleAnyway
        labelSelector:
          matchLabels:
            app.kubernetes.io/name: sonarr
    # Optional: uncomment only to pin the workload to a specific node.
    # nodeName: media-worker-01
  sonarrHttpRouteSpec:
    enabled: true
    hostname: sonarr.example.com
    parentRef:
      group: gateway.networking.k8s.io
      kind: Gateway
      name: media-gateway
      namespace: media
      sectionName: https
```

- **Image and scheduling:** Choose a Sonarr image that can run as the
  configured non-root user and group, and pin it to a version or digest
  for repeatable deployments. Omit `imagePullSecrets` for public images or
  replace `media-registry` with an existing pull Secret in `media`. The
  scheduling settings are optional; adjust or omit them for your cluster.
- **Config storage:** `configVolumeSpec.resources` is the config claim's
  storage size, not a CPU or memory setting. The current schema spells its
  storage class field `StorageClassName` with a capital `S`, unlike
  `MediaLibrary.spec.pvc.storageClassName`.
- **Security:** Sonarr joins the library's `access.sharedGroupId` and uses
  its own pod-level `runAsUser` and `runAsGroup`
  (each defaults to `5000`). For a claim the library provisioned in Sonarr's
  namespace, the shared group is
  also the pod's `fsGroup`, which applies to supported mounts including
  the config claim. The controller also honors
  `seccompProfile`, `seLinuxOptions`, and `appArmorProfile` from the pod-level
  `securityContext`, but currently accepts and does not use
  `containerSecurityContext`.
- **Routing:** For an HTTPRoute, use an existing Gateway and listener that
  accept routes from the `media` namespace and configure DNS for the hostname.
  To opt out, set `enabled: false` and keep `hostname` and `parentRef` in the
  manifest; the schema still requires them. When Gateway API is unavailable,
  the operator skips the HTTPRoute step.
- **Media storage:** Sonarr mounts the library's claim at `/media`, or its
  mirror claim when the library is in another namespace. Sonarr reports
  `MediaLibraryUnavailable` until that claim is available.
