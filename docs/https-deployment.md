# HTTPS deployment

> These instructions apply to the current single-agent implementation, not the planned Local Agent / Remote Controller architecture described in [architecture.md](architecture.md).

Run gitform agent serve with GITFORM_HOST (default 0.0.0.0), GITFORM_PORT (8443), GITFORM_TLS_CERT_FILE, GITFORM_TLS_KEY_FILE and GITFORM_TLS_CLIENT_CA_FILE. TLS client authentication is mandatory. All trusted client certificates have administrative access. Use a dedicated CA and short-lived certificates. No tokens or UI are provided.

Clients set GITFORM_API_URL, GITFORM_CLIENT_TLS_CERT_FILE, GITFORM_CLIENT_TLS_KEY_FILE and GITFORM_CLIENT_TLS_CA_FILE. Server certificates must match the URL hostname. Repository paths must exist on the server; the CLI currently sends its absolute working directory, so mount repositories at matching paths.

The chart expects existing TLS Secret (tls.crt, tls.key, ca.crt), data PVC and repository PVC. Use a single replica. Probes check TCP availability; authenticated GET /health is available. TLS passthrough is required if using an external gateway. Configure the same GitHub App identity and PEM file for local, Docker and Helm deployments. See [installation and setup](installation.md).

Before release, resolve module checksums, format Go sources, run tests and verify the image and chart. Container base image digests still need verification and pinning.
