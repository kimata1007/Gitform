# Installation

These commands describe the planned v0.1.0 distribution. Packages are not yet published or verified. Do not deploy until the release checks pass.

## CLI (Linux and macOS)

Install Git and GitHub CLI separately if running the agent locally. Select linux or darwin and amd64 or arm64.

```sh
VERSION=v0.1.0
OS=linux
ARCH=amd64
gh release download "$VERSION" --repo kimata1007/Gitform --pattern "gitform-$OS-$ARCH.tar.gz" --pattern SHA256SUMS
grep "gitform-$OS-$ARCH.tar.gz$" SHA256SUMS | shasum -a 256 -c -
tar -xzf "gitform-$OS-$ARCH.tar.gz"
sudo install -m 0755 gitform /usr/local/bin/gitform
```

## Docker

```sh
docker pull ghcr.io/kimata1007/gitform:v0.1.0
```

The agent requires TLS server certificate, private key and client CA, persistent state, repositories at matching absolute paths, and separately provisioned Git credentials. Mount these into the container with permissions for UID 10001. The runtime image must include gh before release.

```sh
docker run --rm -p 8443:8443 \
  -v "$PWD/tls:/tls:ro" -v "$PWD/data:/data" \
  -v "$PWD/repos:/repos" -v "$PWD/gh-config:/gh-config" \
  -e GH_CONFIG_DIR=/gh-config \
  -e GITFORM_DB_PATH=/data/state.db \
  -e GITFORM_TLS_CERT_FILE=/tls/tls.crt \
  -e GITFORM_TLS_KEY_FILE=/tls/tls.key \
  -e GITFORM_TLS_CLIENT_CA_FILE=/tls/ca.crt \
  ghcr.io/kimata1007/gitform:v0.1.0
```

Provision the gh configuration externally for the same runtime user using gh auth login. A host keyring is not automatically accessible inside a container. Do not copy credentials into the image or commit them. Git transport authentication is separate.

## Kubernetes / Helm

Create the namespace, existing TLS Secret and two PVCs before installing. The PVC names are gitform-data and gitform-repositories by default. Ensure the repository paths match the CLI paths and UID 10001 can access them.

```sh
kubectl create namespace gitform
kubectl -n gitform create secret generic gitform-tls \
  --from-file=tls.crt --from-file=tls.key --from-file=ca.crt
helm upgrade --install gitform oci://ghcr.io/kimata1007/charts/gitform \
  --version 0.1.0 --namespace gitform --set-string tag=v0.1.0
```

The current chart optionally accepts an externally managed Secret via githubAuth.existingSecret and githubAuth.tokenKey. This injects GH_TOKEN at startup and requires a pod restart after rotation. For gh auth login based operation, external gh configuration mounting must be added or supplied by the operator before use; the current chart does not provide it. Do not put tokens in Helm values.

## Connect the CLI

```sh
export GITFORM_API_URL=https://gitform.example.com:8443
export GITFORM_CLIENT_TLS_CERT_FILE=/path/to/client.crt
export GITFORM_CLIENT_TLS_KEY_FILE=/path/to/client.key
export GITFORM_CLIENT_TLS_CA_FILE=/path/to/ca.crt
gitform status
```

Use a server hostname matching its certificate. See [HTTPS deployment](https-deployment.md). All trusted client certificates have administrative access.

## Release checklist

- Verify CI, pinned image digests and tool versions.
- Verify runtime gh, Git authentication, mTLS and real agent operation.
- Verify Docker and Helm pull/install; set GHCR packages public if intended for anonymous access.
- Verify checksums and supported architectures. The initial container workflow targets amd64 only.
- Publish the draft CLI release only after all checks pass.
