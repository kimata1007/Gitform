# Gitform

Declarative Git operations for AI agents and developers.

Gitform aims to turn YAML declarations into meaningful Git commits, pushes, and pull requests through a local agent, without interrupting development. A local SQLite store tracks operation identities and supports crash recovery without adding Gitform-specific metadata to published Git history.

## Status

Early design stage.

## Design

- [Architecture (Japanese)](docs/architecture.md)
- [C4 and sequence diagrams (Japanese)](docs/diagrams.md)

## Installation

Run the agent locally, in Docker, or with Helm. The agent uses one GitHub App installation for both Git and GitHub API operations. See [installation and setup](docs/installation.md).
