# Gitform

Declarative Git operations for AI agents and developers.

Gitform aims to turn YAML declarations into meaningful Git commits, pushes, and pull requests through a local agent, without interrupting development. A local SQLite store tracks operation identities and supports crash recovery without adding Gitform-specific metadata to published Git history.

## Status

The current single-agent implementation is available. The next architecture separates the Local Agent and Remote Controller; see the architecture document for the design and its implementation status.

## Design

- [Architecture (Japanese)](docs/architecture.md)

## Installation

Run the agent locally, in Docker, or with Helm. The agent uses one GitHub App installation for both Git and GitHub API operations. See [installation and setup](docs/installation.md).
