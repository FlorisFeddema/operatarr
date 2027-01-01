# MediaLibrary examples

These examples assume the Operatarr CRDs and operator are installed and the
`media` namespace exists. Replace example storage names with values from your
cluster. The operator writes `status`. Either manifest provides the
`media/tv-library` resource referenced by the [Sonarr example](sonarr.md).

Sonarr can use a MediaLibrary in its own namespace or, if the library allows
it, from another namespace through a mirror; see
[Share with other namespaces](#share-with-other-namespaces).

## Provision a claim

The operator creates a `ReadWriteMany` PVC named `tv-library` in the `media`
namespace and runs an initialization Job. Use a storage class that supports
`ReadWriteMany`. The created claim is owned by the MediaLibrary and is subject
to Kubernetes garbage collection when the MediaLibrary is deleted. Whether
the underlying volume and data are retained depends on the bound PV's reclaim
policy.

```yaml
apiVersion: feddema.dev/v1alpha1
kind: MediaLibrary
metadata:
  name: tv-library
  namespace: media
spec:
  pvc:
    size: 500Gi
    storageClassName: shared-media
    annotations:
      example.com/backup-policy: daily
  access:
    sharedGroupId: 5100
```

The initializer sets `movies`, `tv`, and `music` to mode `2770`: writable
by the owner and shared group, with new entries inheriting the directory's
group. It does not rewrite existing files. Use a storage backend that
supports POSIX group permissions and either honors Kubernetes `fsGroup`
or already makes the claim root writable by the initializer and traversable
by consumers. Configure apps to create group-writable files and directories
if other apps should be able to modify them.
The example PVC annotation does not configure backups on its own.

## Use an existing claim

Use this manifest **instead of** the provisioning example. The claim
`existing-tv-data` must already exist in `media` and declare
`ReadWriteMany`. Operatarr does not run its initialization Job for an
existing claim, so prepare the data and its permissions beforehand. Operatarr
does not take ownership of the claim or delete it with the MediaLibrary. Do not
combine `pvcName` with `size`, `storageClassName`, or `annotations`.

```yaml
apiVersion: feddema.dev/v1alpha1
kind: MediaLibrary
metadata:
  name: tv-library
  namespace: media
spec:
  pvc:
    pvcName: existing-tv-data
  access:
    sharedGroupId: 5100
```

Prepare the claim root and media directories for group `5100` before using
this example. Sonarr joins that group without setting a pod-wide `fsGroup`,
so Kubernetes is not asked to change ownership on the existing media claim.
Sonarr's separate config claim must already be writable by its configured
user or group; if the storage class doesn't provide that, prepare the
`config-sonarr-0` claim separately for the Sonarr example.

Every MediaLibrary requires `spec.access.sharedGroupId`. Choose the group
before creating the library; it cannot be changed afterward.

## Share with other namespaces

List the namespaces that may use the library in `spec.allowedNamespaces`.
The library's own namespace is always allowed. Workloads in other
namespaces cannot use the library unless their namespace is listed.

```yaml
apiVersion: feddema.dev/v1alpha1
kind: MediaLibrary
metadata:
  name: tv-library
  namespace: media
spec:
  allowedNamespaces:
    - downloads
  pvc:
    pvcName: existing-tv-data
  access:
    sharedGroupId: 5100
```

A pod can only mount a claim in its own namespace, and a PersistentVolume
binds to only one claim. For each listed namespace that exists, the operator
therefore creates a mirror: a PersistentVolume that points at the same
storage as the library's bound volume, and a claim named
`<library namespace>-<library name>` (here `media-tv-library`) pre-bound to
it. `status.mirrors` reports each mirror's claim, volume, and phase, and the
`MirrorsReady` condition summarizes them. A Sonarr in `downloads` that
references `media/tv-library` mounts the mirror claim once it is `Bound`.

Supported backends:

- The [NFS CSI driver](https://github.com/kubernetes-csi/csi-driver-nfs)
  (`nfs.csi.k8s.io`). The volume must set the `server` and `share` volume
  attributes, and a `subdir` must already be resolved rather than a `${...}`
  template. Each mirror gets its own volume handle so kubelet mounts it
  separately.
- CephFS through [ceph-csi](https://github.com/ceph/ceph-csi), including
  Rook's `<namespace>.cephfs.csi.ceph.com` drivers. A mirror is a static
  ceph-csi volume with the same `clusterID`, `fsName`, and path: the
  `subvolumePath` of a dynamically provisioned volume, or the `rootPath` of a
  static one. Encrypted and snapshot-backed volumes are not supported.

  Static volumes mount with ceph-csi user credentials, a Secret with
  `userID` and `userKey`. Mirrors reference the node stage Secret of the
  library's volume by default. Rook's node Secret only holds admin
  credentials, so for Rook-provisioned volumes set
  `spec.mirrorNodeStageSecretRef` to a Secret with user credentials that
  may access the file system. The operator never reads this Secret.

  ```yaml
  spec:
    allowedNamespaces:
      - downloads
    mirrorNodeStageSecretRef:
      name: media-cephfs-user
      namespace: rook-ceph
  ```

The library's volume must be a `ReadWriteMany` filesystem volume provided by
a supported CSI driver. In-tree volume plugins, including `nfs`, and other
backends report `Unsupported`, and the operator does not create the mirror.

- **Access:** Allowed namespaces get the same read and write access as the
  library's namespace; the shared group's permissions still apply. Sonarr
  does not set `fsGroup` on a mirror, so prepare permissions as for an
  existing claim.
- **Namespaces:** The operator does not create namespaces. A listed namespace
  that does not exist reports `NamespaceNotFound` and gets its mirror when it
  is created.
- **Conflicts:** If a claim or volume that the operator does not manage
  already uses a mirror's name, the mirror reports `Conflict` and the
  operator leaves that object alone.
- **Removal:** Removing a namespace from the list, or deleting the library,
  deletes the mirror claim and then its volume. Kubernetes keeps a claim
  while pods still mount it, and a library being deleted waits until all its
  mirrors are gone. Mirror volumes use the `Retain` reclaim policy, so
  removing a mirror never deletes data. The operator never modifies the
  library's own claim or volume.
