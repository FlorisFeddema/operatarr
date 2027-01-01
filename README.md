# operatarr

**operatarr** is a Kubernetes operator designed to simplify the deployment and management of the Arr Stack of applications. The Arr Stack includes popular tools for automating and organizing media downloads, such as Radarr, Sonarr, Lidarr, and more.  
 
With operatarr, you can easily orchestrate the lifecycle of these applications in your Kubernetes clusters, ensuring automated updates, consistent configuration, seamless scaling, and robust monitoring. This operator streamlines complex operations, empowering you to run your media management stack reliably and efficiently in cloud-native environments.

## Features

TODO: List key features and functionalities.

## Installation

TODO: Provide installation instructions.

## Usage

See the [MediaLibrary examples](docs/crd-examples/medialibrary.md) and
[Sonarr example](docs/crd-examples/sonarr.md) for complete manifests, example
values, and current limitations.

## CI

Argo Workflows and Argo Events manifests for running this repository's CI from an external Argo installation live in [ci/argo/README.md](ci/argo/README.md).

GitHub Actions runs `make test` with race detection and coverage enabled. This
downloads the Makefile's pinned envtest binaries and runs unit and controller
tests against an isolated local API server; no existing cluster is required.
The cluster-dependent e2e suite is excluded and remains available through
`make test-e2e` against a configured kind cluster.

The current engineering intake and prioritized follow-up work are tracked in
[docs/roadmap.md](docs/roadmap.md).

## Contributing

Contributions are welcome! Please open issues or submit pull requests.

### Logging and errors

The operator and jobrunner use structured zap logging through `logr`. Both
executables expose the standard zap flags. Use `--zap-devel=false` for
production JSON output and `--zap-log-level=debug` when diagnosing routine
reconciliation steps. Existing development-mode defaults are unchanged.

Info logs describe startup, lifecycle transitions, and successful resource
changes; no-op reconciliation and dependency checks are debug logs. Returned
reconciliation failures are logged once by controller-runtime, which applies
its retry backoff. A deleted primary resource is not an error; missing
dependencies still surface as errors and through the existing status conditions.
Failed initialization Jobs retain their status-driven behavior and are logged
when their failure condition changes, rather than on every reconciliation.
The jobrunner logs initialization errors once and exits nonzero.

Implementation conventions for contributors and coding agents are in
[AGENTS.md](AGENTS.md#error-handling-and-logging).

### Development container

Open the repository in a Dev Container to use Go, common Go development tools,
kubectl, kind, and Podman. The Go feature installs its tools at their latest
versions when the container is built. Run `make build`, `make test`, or
`make lint` as needed. On creation, the container runs Make targets to
install the pinned controller-gen, setup-envtest, Kubernetes envtest assets,
and golangci-lint. Kustomize is installed on demand. The container stores them in
`~/.cache/operatarr/bin` to avoid reusing host binaries from the workspace's
`bin/` directory. In particular, `make lint` uses the Makefile's pinned linter,
not the one installed by the Go feature.

The container does not automatically mount Kubernetes credentials or a host
container-engine socket. To access a cluster, provide a kubeconfig and any
credentials it references, and ensure the cluster API is reachable from the
container. Image builds and kind-based e2e tests also need a working container
engine. The devcontainer enables privileged mode for nested Podman; rebuild
the container after changing this setting. This grants broad privileges to
the development container, so only use it with trusted code. It still does
not mount a host container-engine socket or Kubernetes credentials.

### Local kind e2e cluster

The e2e suite does not create its cluster. It installs and removes resources
in the cluster selected by `KUBECONFIG`. Use a dedicated disposable cluster
and kubeconfig, not your normal cluster context.

Use rootful nested Podman to avoid rootless kind's systemd and cgroup
delegation requirements. Run image builds, kind image loading, and the suite
with the same Podman user. The [kind configuration](hack/kind-e2e.yaml) uses
containerd's native snapshotter to avoid nested overlay mounts. The build
uses the devcontainer network to avoid nested Podman DNS timeouts:

```sh
e2e_dir=$(mktemp -d)
sudo -A podman info
sudo -A env PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin KIND_EXPERIMENTAL_PROVIDER=podman \
  kind create cluster --name operatarr-e2e \
  --config hack/kind-e2e.yaml --kubeconfig "$e2e_dir/kubeconfig"
sudo -A env PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin \
  KIND_EXPERIMENTAL_PROVIDER=podman KIND_CLUSTER=operatarr-e2e \
  KUBECONFIG="$e2e_dir/kubeconfig" LOCALBIN="$LOCALBIN" \
  make test-e2e E2E_SNAPSHOTTER=native E2E_BUILD_FLAGS=--network=host
```

The suite removes its namespaces but leaves the cluster and CRDs
available for reruns. It uses `make deploy`, which updates the local
manager overlay's image; use a temporary copy of your checkout if you want
to leave it unchanged. For a standard Docker-backed kind cluster, use
`KIND_EXPERIMENTAL_PROVIDER=docker` and omit the Podman-specific flags and
kind configuration.

If `podman info` fails, resolve the container-engine setup before creating
the cluster. Privileged mode cannot override restrictions imposed by an
outer rootless engine or the host. The current e2e suite verifies that the
operator starts, creates a MediaLibrary's claim, and releases its finalizer.
It does not yet run MediaLibrary initialization, cross-namespace mirrors, or
Sonarr.

## License

This project is licensed under the Apache License 2.0. See the [LICENSE](LICENSE) file for details.

## Contact

Maintained by [Floris Feddema](https://github.com/FlorisFeddema).

---

*Please update this README with specific details about operatarr as your project evolves.*
