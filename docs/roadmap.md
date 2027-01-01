# Operatarr intake and improvement roadmap

This document records the repository intake and sequences follow-up work. It
reflects the current implementation, not the broader ARR-stack vision: the
repository currently implements Sonarr and MediaLibrary resources.

## Current strengths

- The project follows familiar Go, controller-runtime, and Kubebuilder
  conventions, with separate API, controller, jobrunner, and deployment areas.
- Controllers use owner references and `CreateOrPatch` for managed resources.
- The manager detects Gateway API availability and conditionally registers an
  HTTPRoute watch.
- Managed application and initialization containers already apply several
  useful security settings, including non-root execution and dropped
  capabilities.
- GitHub Actions runs build and lint checks. `make test` provisions its pinned
  envtest assets, and the controller test suite uses the configured envtest
  assets instead of a platform-specific path. Cluster e2e tests are separate.
- The scheduled Dev Container lockfile workflow refreshes pinned feature
  versions and digests.

## Main findings

### Reconciliation correctness

- MediaLibrary requires a shared group. Sonarr uses its own pod identity,
  with defaults when the user or primary group is omitted.
- MediaLibrary initialization Jobs and referenced MediaLibrary changes enqueue
  reconciliations so status and dependent resources can catch up.
- Missing or invalid pre-existing PVCs keep MediaLibrary uninitialized and
  report an unavailable condition; dependency errors use controller-runtime's
  rate-limited retry behavior.
- Sonarr reports unavailable dependencies and reconciliation failures in its
  status. Condition reason and message updates are retained without resetting
  transition time unless the condition status changes.
- Sonarr skips HTTPRoute reconciliation when Gateway API is unavailable and
  continues reconciling its other resources.

### Storage and integration

- Sonarr mounts the MediaLibrary's `ReadWriteMany` claim in the same namespace,
  or a mirror of it in a namespace the library allows (2a). Operatarr uses an
  existing claim or creates one for a StorageClass to provision.
- HTTPRoute is enabled by default, but skipped if Gateway API is unavailable;
  other Sonarr resources continue reconciling.

### API, documentation, and product scope

- MediaLibrary PVC validation markers do not currently produce the intended
  validation in the generated CRD; one expression refers to `resources` while
  the API field is `size`.
- MediaLibrary printer columns refer to status paths that do not match the
  implemented status fields, and the size column has an unsuitable type.
- The README feature and installation sections and both packaged resource
  samples remain placeholders. The [MediaLibrary](crd-examples/medialibrary.md)
  and [Sonarr](crd-examples/sonarr.md) examples document the current configuration.
- Additional ARR applications are aspirations, not currently implemented
  resources.

## Prioritized plan

### 0. Test and CI foundation — complete

- [x] Make CI run the Makefile test target, which provisions envtest assets.
- [x] Avoid hardcoded OS/architecture-specific envtest asset paths.
- [x] Keep cluster-dependent e2e tests outside the normal controller test run.
- [x] Verify operator deployment readiness on a disposable kind cluster without
  depending on optional cert-manager or Prometheus installations.
- [x] Select the latest published envtest assets within Kubernetes 1.35; the
  former 1.35.10 patch pin was not available from the asset index.

### 1. Reconciliation reliability — in progress

- [x] Require a MediaLibrary shared group and safely handle omitted Sonarr
  identity fields.
- [x] Test required group access and Sonarr identity defaults.
- [x] Add focused tests for the remaining status and error paths.
- [x] Observe initialization Job changes and reconcile Sonarr when its
  referenced MediaLibrary changes.
- [x] Define retry behavior and conditions for resources waiting on dependencies:
  report unavailable status and return errors for controller-runtime's
  rate-limited retries; dependency watches trigger reconciliation when the
  dependency changes.
- [x] Make Gateway API availability non-blocking for Sonarr features that do
  not require HTTPRoute.

**RBAC approval:** Approved for manager `batch/jobs` permissions limited to
`create`, `get`, `list`, and `watch`, required by initialization and Job watches.

### 2. Storage design and completion

- [x] Approve same-namespace `ReadWriteMany` claims. MediaLibrary owns the
  claims it creates, which are subject to Kubernetes garbage collection when
  the MediaLibrary is deleted. It does not take ownership of existing claims.
- [x] Mount the selected MediaLibrary PVC directly from Sonarr in the same
  namespace.
- [x] Same-namespace consumers do not use operator-managed PVs. Claim binding
  and PV lifecycle remain with Kubernetes and the storage administrator.
  Cross-namespace consumers use the mirror PVs described in 2a.
- [ ] Test the supported access modes and namespace cases.

**Approval gate:** Obtain approval before changing storage behavior or deletion
policy.

### 2a. Cross-namespace sharing with mirror PVs — in progress

A MediaLibrary lists the namespaces that may use it in
`spec.allowedNamespaces`. For each listed namespace that exists, the
MediaLibrary controller creates a mirror: a PV that points at the same
backing storage as the library's bound PV, and a claim pre-bound to it. A pod
can only mount a claim in its own namespace, and a PV binds to only one
claim. See the [MediaLibrary examples](crd-examples/medialibrary.md#share-with-other-namespaces)
for usage and limitations.

#### Design

- **Opt-in by the library owner.** `spec.allowedNamespaces` replaces the
  removed `crossNamespaceAccess` field and is empty by default. Only the
  library's namespace can grant access to its data; there are no selectors
  or wildcards.
- **Consumers.** Sonarr uses `mediaLibraryRef.namespace`. A cross-namespace
  reference is accepted only from an allowed namespace. Sonarr mounts the
  mirror claim reported in `status.mirrors` and stays unavailable until it
  is bound. Sonarr does not set `fsGroup` on a mirror.
- **Eager mirrors.** Mirrors are created once the library is initialized and
  its claim is bound, independent of consumers, so cleanup depends only on
  the allowlist. The operator does not create namespaces.
- **Mirror PV.** It copies the volume source, capacity, mount options, and
  node affinity of the library's bound PV, only after confirming that PV's
  `claimRef` matches the library claim's UID. It uses `ReadWriteMany`, an
  empty storage class, the `Retain` reclaim policy, and a `claimRef`
  pre-bound to the mirror claim. The source PV and claim are never modified.
- **Mirror claim.** It is named `<library namespace>-<library name>`,
  shortened with a hash when necessary, and labeled with the library's UID.
  The operator never adopts an existing claim or PV without that label and
  reports `Conflict` instead.
- **Backends.** Only CSI volumes can be mirrored; in-tree volume plugins such
  as `nfs` are not supported. The `nfs.csi.k8s.io` driver is supported. NFS
  CSI mirrors get a unique volume handle and reuse the
  source's `server`, `share`, and resolved `subdir` attributes. ceph-csi
  CephFS volumes, including Rook's `<namespace>.cephfs.csi.ceph.com`
  drivers, are mirrored as static volumes of the same `clusterID`, `fsName`,
  and path, taken from `subvolumePath` or a static source's `rootPath`.
  Encrypted and snapshot-backed CephFS volumes are not supported. Static
  volumes mount with user credentials, so mirrors reference the source's
  node stage Secret unless `spec.mirrorNodeStageSecretRef` overrides it, as
  Rook-provisioned volumes require. Other backends report `Unsupported`.
- **Cleanup.** The MediaLibrary finalizer deletes mirror claims, then mirror
  PVs whose claims are gone, and is released only when none remain. Claim
  protection defers this while consumers still mount a mirror, so the
  library's own claim is not garbage-collected while mirrors are in use.
  Removing a namespace from the allowlist deletes that mirror. A mirror PV
  whose claim disappeared, for example because its namespace was deleted, is
  removed and recreated. Retained mirror PVs never delete data.
- **Watches and cache.** The controller watches labeled mirror claims and
  PVs and namespaces. The manager caches only mirror PVs and reads the
  library's bound PV through the uncached API reader.
- **Status.** `status.mirrors` lists the namespace, claim, volume, phase, and
  message of each mirror, and the `MirrorsReady` condition summarizes them.

#### Security and operational notes

- Allowed namespaces get the same read and write access as the library's
  own namespace. Group-based permissions still apply.
- The operator copies node secret references, such as CSI
  `nodeStageSecretRef`, without modifying them. It never reads Secret
  contents.
- The operator creates PVs only from the PV bound to the library's claim,
  never from arbitrary PVs.
- SELinux mount relabeling and some CSI drivers can conflict when the same
  storage is mounted through several PVs. Only the listed drivers are
  supported.

**Approvals:** The missing manager permissions; the API change; cluster-scoped
PV `get`, `list`, `watch`, `create`, and `delete`; namespace `get`, `list`, and
`watch`; PVC `delete`; finalizer cleanup with `Retain` mirror PVs; and the
optional `spec.mirrorNodeStageSecretRef` field for CephFS mirrors are approved.

#### Steps

- [x] Add the missing manager permissions for the PVCs, Services,
  StatefulSets, and HTTPRoutes the controllers manage.
- [x] Replace `crossNamespaceAccess` with `allowedNamespaces` and add
  `status.mirrors`.
- [x] Grant PV and namespace permissions for mirrors.
- [x] Implement mirror reconciliation and finalizer cleanup in the MediaLibrary
  controller. The finalizer previously never released deleted libraries.
- [x] Resolve cross-namespace Sonarr references through mirror claims.
- [x] Add envtest tests for the allowlist, conflicts, mirror objects,
  unsupported backends, and cleanup. envtest does not bind PVs, so tests set
  binding status directly.
- [x] Document setup, supported backends, and limitations.
- [x] Mirror ceph-csi CephFS volumes, including Rook-provisioned ones, as
  static volumes, with an optional node stage Secret override.
- [ ] Verify CephFS mirrors against a live Rook cluster; tests only cover the
  generated volumes.
- [ ] Extend kind e2e tests with an in-cluster NFS server and the NFS CSI
  driver. Cover cross-namespace mounting, allowlist removal, library deletion,
  and data retention. The current kind configuration cannot pull registry
  images, so this also needs a fix to the kind configuration.
- [x] Release Sonarr's finalizer on deletion; owned resources are removed
  through owner references. Previously deleted Sonarr resources remained.

#### Review follow-ups (to discuss)

A design review of the mirror implementation raised these issues. Each needs a
decision before work starts; several change storage, deletion, workload, or
API behavior and need approval.

- [ ] **Mirror ownership.** Ownership relies on the library UID label, which
  PVC editors can set, and mirror PVs are pre-bound by claim name only.
  Cleanup deletes any labeled claim in a no-longer-allowed namespace. Consider
  pre-binding mirror PVs to the claim UID and checking the expected name and
  binding before deleting a claim or reporting `Bound`. Impact is limited to
  namespaces already in `allowedNamespaces`.
- [ ] **Safe deletes.** Deletes have no UID or resource-version
  preconditions, so a same-name replacement could be deleted. Finalization
  lists mirrors from the cache, which can miss a mirror created just before.
  Consider delete preconditions and live reads during finalization.
- [ ] **Revocation with running consumers.** Removing a namespace from
  `allowedNamespaces`, or deleting the library, only makes Sonarr report an
  error; its StatefulSet keeps the mirror mounted. PVC protection then keeps
  the mirror claim, and the library finalizer, waiting indefinitely. Options
  include scaling owned workloads to zero on confirmed revocation or deletion
  (not on transient lookup failures) and documenting that other consumers
  need manual intervention.
- [ ] **Drift.** Existing mirror PVs are never compared with the desired
  volume source. Changing `pvc.pvcName`, replacing the source claim, or
  correcting `mirrorNodeStageSecretRef` leaves the old mirror in place, still
  reported as `Bound`. Consider recording the source identity and
  configuration on mirrors, reporting drift, and defining a drain-and-recreate
  path.
- [ ] **Secret reference scope.** Anyone who can edit a MediaLibrary can point
  `mirrorNodeStageSecretRef` at a Secret in any namespace, delegating its use
  to the CSI driver; the Secret contents are not exposed to pods. Options:
  require the Secret to be in the source volume's node stage Secret namespace,
  require an opt-in annotation on the Secret (needs Secret `get`), or only
  document the risk.
- [ ] **Retries.** Conflicts caused by unlabeled PVCs or PVs are never
  retried once the blocker is removed, because those objects are not watched
  or cached. Source PV changes are not watched either. Consider a periodic
  requeue while any mirror is unresolved, or revalidating sources
  periodically.
- [ ] **CephFS flag parsing.** `staticVolume`, `encrypted`, and
  `backingSnapshot` only match the literal `"true"`, whereas ceph-csi uses
  `strconv.ParseBool`; for example, `encrypted: "True"` bypasses the
  rejection. Parse flags like ceph-csi and reject malformed values.

### 3. Status and API correctness

- [x] Ensure initialization and readiness status never report success for
  unusable dependencies.
- [x] Update existing conditions when their reason or message changes, while
  preserving transition-time semantics.
- [ ] Correct MediaLibrary PVC validation and printer columns.
- [ ] Report observed generation consistently where appropriate.

**Approval gate:** Obtain explicit approval before editing API types, markers,
or generated CRD schema. Regenerate manifests only after approval.

### 4. Usability and docs

- [ ] Replace README placeholders with supported features, install instructions,
  prerequisites, and a working usage path.
- [x] Document complete example manifests for MediaLibrary and Sonarr.
- [ ] Replace placeholder samples with valid MediaLibrary and Sonarr examples.
- [ ] Document Gateway API and storage requirements, including limitations.
- [ ] Clearly separate implemented resources from future product scope.

### 5. Architecture and product expansion

- [ ] Reassess common controller behavior after correctness work; extract only
  genuinely shared logic.
- [ ] Keep reconciliation steps explicit and ordered by dependency; avoid a
  generic controller framework without demonstrated duplication.
- [ ] Decide whether to add other ARR applications after the existing
  Sonarr/MediaLibrary path is reliable and documented.

## Working and validation rules

- Work top-down by phase; keep changes focused and update this checklist as
  work lands.
- Preserve per-reconcile state, idempotency, ownership, error propagation, and
  retry behavior.
- Do not change CRD schemas, expand RBAC, or alter storage/deletion behavior
  without the approvals listed above.
- For Go changes, run focused tests, then `make vet` and `go build ./...`.
  Controller or API changes also require the controller test suite.
- Run e2e tests only against an explicitly approved test cluster. The ordinary
  test target must not depend on a live cluster.
