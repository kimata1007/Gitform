# Installation

> These instructions apply to the current single-agent implementation, not the planned Local Agent / Remote Controller architecture described in [architecture.md](architecture.md).

The CLI targets Linux and macOS on amd64 and arm64. The container targets Linux
on amd64 and arm64. Set the version to a published release before using the
installation commands.

## CLI

Install Git 2.31 or later on the host running the agent. Select `linux` or
`darwin` and `amd64` or `arm64`. The download example uses GitHub CLI.

```sh
VERSION=vX.Y.Z
OS=linux
ARCH=amd64
gh release download "$VERSION" --repo kimata1007/Gitform --pattern "gitform-$OS-$ARCH.tar.gz" --pattern SHA256SUMS
grep "gitform-$OS-$ARCH.tar.gz$" SHA256SUMS | shasum -a 256 -c -
tar -xzf "gitform-$OS-$ARCH.tar.gz"
sudo install -m 0755 gitform /usr/local/bin/gitform
```

## Create and install a GitHub App

1. In the owning user or organization's settings, open **Developer settings →
   GitHub Apps → New GitHub App**. Create a private app and disable webhooks.
2. Configure these repository permissions.

   | Permission | Access | Used for |
   | --- | --- | --- |
   | Metadata | Read | Resolve the repository's numeric ID |
   | Contents | Read and write | Read Git refs and push the declared branch |
   | Pull requests | Read and write | Read PRs and reviews, create or edit a PR, change its state or draft status |
   | Checks | Read | Read check runs on the PR head commit |

   Leave Actions, Commit statuses, Workflows, Administration, Secrets and
   Deployments without access. Use a separately authorized identity for
   workflow-file changes.
3. Copy the **App ID** from the app's General settings. In **Private keys**,
   generate and download a PEM file.
4. Select **Install App** and choose **Only select repositories**. Select the
   repositories Gitform may manage. Open the installation's settings page and
   copy the numeric **Installation ID** from the URL ending in
   `/settings/installations/<id>`.

See GitHub's [permission guide](https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/choosing-permissions-for-a-github-app),
[private key guide](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/managing-private-keys-for-github-apps)
and [installation authentication guide](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/authenticating-as-a-github-app-installation).

## Run the agent locally

Keep the PEM outside the repository and readable only by the runtime user.
Provide the three App settings and the existing [mTLS settings](https-deployment.md).

```sh
chmod 600 /secure/path/gitform-app.pem
export GITFORM_GITHUB_APP_ID='<app-id>'
export GITFORM_GITHUB_APP_INSTALLATION_ID='<installation-id>'
export GITFORM_GITHUB_APP_PRIVATE_KEY_FILE=/secure/path/gitform-app.pem
export GITFORM_HOST=127.0.0.1
export GITFORM_TLS_CERT_FILE=/path/to/server.crt
export GITFORM_TLS_KEY_FILE=/path/to/server.key
export GITFORM_TLS_CLIENT_CA_FILE=/path/to/client-ca.crt
gitform agent serve
```

Use a GitHub.com remote such as `https://github.com/OWNER/REPO.git` or
`git@github.com:OWNER/REPO.git`. The agent uses HTTPS for both forms and leaves
the saved remote URL intact. The effective push destination must be a single
GitHub.com URL. GitHub Enterprise Server is unsupported. Authenticated pushes
run in an isolated Git directory and bypass local Git configuration, credential
helpers and hooks. The Git subprocess connects directly over HTTPS.
Enforce required checks on GitHub.

The agent reads the key at startup and issues an installation token on demand.
It caches the token in memory and renews it on a subsequent operation when it
nears expiration. Restarting the process or recreating a container or pod only
requires access to the same configuration and PEM.

## Run the agent in Docker

Mount TLS material, the App PEM, persistent state and repositories. The agent
runs as UID 10001. Make the key readable by that identity and give it the
repository and state directory permissions it needs. Use repository paths that
match the paths sent by the CLI.

```sh
docker run --rm -p 127.0.0.1:8443:8443 \
  -v "$PWD/tls:/tls:ro" -v "$PWD/data:/data" -v "$PWD/repos:/repos" \
  --mount "type=bind,src=$GITFORM_GITHUB_APP_PRIVATE_KEY_FILE,dst=/github-app/private-key.pem,readonly" \
  -e GITFORM_GITHUB_APP_ID -e GITFORM_GITHUB_APP_INSTALLATION_ID \
  -e GITFORM_GITHUB_APP_PRIVATE_KEY_FILE=/github-app/private-key.pem \
  -e GITFORM_DB_PATH=/data/state.db \
  -e GITFORM_TLS_CERT_FILE=/tls/tls.crt \
  -e GITFORM_TLS_KEY_FILE=/tls/tls.key \
  -e GITFORM_TLS_CLIENT_CA_FILE=/tls/ca.crt \
  "ghcr.io/kimata1007/gitform:$VERSION"
```

## Deploy with Helm

Create the namespace, TLS Secret and PVCs before installing. The default PVC
names are `gitform-data` and `gitform-repositories`. Make the repository
paths accessible to UID 10001.

```sh
kubectl create namespace gitform
kubectl -n gitform create secret generic gitform-tls \
  --from-file=tls.crt --from-file=tls.key --from-file=ca.crt
kubectl -n gitform create secret generic gitform-github-app \
  --from-literal=app-id="$GITFORM_GITHUB_APP_ID" \
  --from-literal=installation-id="$GITFORM_GITHUB_APP_INSTALLATION_ID" \
  --from-file=private-key.pem="$GITFORM_GITHUB_APP_PRIVATE_KEY_FILE"
helm upgrade --install gitform oci://ghcr.io/kimata1007/charts/gitform \
  --version "${VERSION#v}" --namespace gitform
```

The published Chart sets the image tag from its app version. To render the source
Chart, pass `--set-string tag="$VERSION"`. Set `githubApp.existingSecret` if
using a different Secret name. The pod waits for required Secret entries if
they are missing. The deployment mounts only the PEM read-only, and the
configured filesystem group can read it. Use Secret encryption at rest and
restrict Secret access with RBAC. The same three settings apply in all
deployments. Credentials from a previous GitHub CLI login and its optional
Secret or volume can be removed after migration.

## Connect the CLI

```sh
export GITFORM_API_URL=https://localhost:8443
export GITFORM_CLIENT_TLS_CERT_FILE=/path/to/client.crt
export GITFORM_CLIENT_TLS_KEY_FILE=/path/to/client.key
export GITFORM_CLIENT_TLS_CA_FILE=/path/to/ca.crt
gitform status
```

Use a hostname in the server certificate. All trusted client certificates have
administrative access to the agent.

## Protect repositories

Configure a GitHub ruleset or branch protection for `main`, release branches
and any other critical branch. Require PRs, required CI checks and review
approvals. Block force pushes and deletion. Keep the Gitform App out of
the bypass list. Permit ordinary pushes to the declared work branches.
If protecting release tags, verify that the existing tagpr workflow can still
create its release tags. Release workflows use their own GitHub Actions
`GITHUB_TOKEN`.

## Rotate or troubleshoot credentials

Generate a new PEM in the App settings, replace the file or update the Secret,
restart the agent and verify a GitHub operation before deleting the old key.
If a key is exposed, remove it promptly and handle any already issued tokens
separately. An exposed key can issue tokens for the App's installations.
Keep the App's installation scope and permissions narrow. Processes with
access to the agent's memory or child process environment can read credentials.

Startup errors identify invalid IDs or an unreadable or invalid PEM. For an
HTTP 401, verify the App identity, key and installation. For a 403, check
repository access, permissions, rulesets and rate limits. Network and server
errors surface when an operation runs. Git transport failures report the
operation and exit status without exposing Git's raw output. Use
`gitform status` and `gitform events` to inspect outcomes. Inspect the remote
state before taking action after an unknown push or PR creation result.

A live GitHub App deployment, including permission checks, key rotation and
pod restart, still requires validation with a dedicated test installation.

## Release publication

After tagpr creates a version tag, the CLI workflow stages the archives and
checksums in a draft GitHub Release while the package workflow pushes the
Docker image and Helm chart. The final job checks anonymous access to the OCI
packages, publishes the GitHub Release and checks anonymous access to every
CLI asset.

For the first release in a new namespace, set the two GHCR packages
(`gitform` and `charts/gitform`) to **Public** in their GitHub package
settings. If OCI verification fails due to visibility, correct the package
settings and rerun the failed job in the same tagpr run. The draft and tagged
artifacts from the successful jobs are reused.
