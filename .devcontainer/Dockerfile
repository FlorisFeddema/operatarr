FROM mcr.microsoft.com/devcontainers/base:ubuntu@sha256:e15941f70f26542ef9b0ef4bb64f88b8ecdfe8c3372e730ab6e405792805e742

ARG TARGETARCH
# renovate: datasource=github-releases depName=kubernetes/kubernetes
ARG KUBECTL_VERSION=v1.38.0
# renovate: datasource=github-releases depName=kubernetes-sigs/kind
ARG KIND_VERSION=v0.33.0

# kind mounts /lib/modules into its nodes; the devcontainer image has none.
RUN apt-get update \
    && apt-get install --yes --no-install-recommends \
        aardvark-dns ca-certificates curl fuse-overlayfs make nftables podman slirp4netns uidmap \
    && apt-get clean \
    && find /var/lib/apt/lists -maxdepth 1 -type f -delete \
    && mkdir -p /lib/modules

RUN set -eux; \
    case "${TARGETARCH}" in amd64|arm64) ;; *) echo "Unsupported architecture: ${TARGETARCH}" >&2; exit 1 ;; esac; \
    cd /tmp; \
    curl --fail --location --silent --show-error --output kubectl \
        "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl"; \
    curl --fail --location --silent --show-error --output kubectl.sha256 \
        "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl.sha256"; \
    echo "$(cat kubectl.sha256)  kubectl" | sha256sum --check; \
    install kubectl /usr/local/bin/kubectl; \
    curl --fail --location --silent --show-error --output "kind-linux-${TARGETARCH}" \
        "https://github.com/kubernetes-sigs/kind/releases/download/${KIND_VERSION}/kind-linux-${TARGETARCH}"; \
    curl --fail --location --silent --show-error --output "kind-linux-${TARGETARCH}.sha256sum" \
        "https://github.com/kubernetes-sigs/kind/releases/download/${KIND_VERSION}/kind-linux-${TARGETARCH}.sha256sum"; \
    sha256sum --check "kind-linux-${TARGETARCH}.sha256sum"; \
    install "kind-linux-${TARGETARCH}" /usr/local/bin/kind; \
    rm -f kubectl kubectl.sha256 "kind-linux-${TARGETARCH}" "kind-linux-${TARGETARCH}.sha256sum"
