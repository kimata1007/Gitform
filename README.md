# Gitform

Declarative Git operations for AI agents and developers.

Gitform aims to turn YAML declarations into meaningful Git commits, pushes, and pull requests through a local agent, without interrupting development. A local SQLite store tracks operation identities and supports crash recovery without adding Gitform-specific metadata to published Git history.

## Status

An initial Go implementation is available for Linux and macOS. It provides a local agent, strict YAML validation, isolated Git plumbing commits, SQLite operation state, explicit fast-forward pushes, and pull request management through the authenticated `gh` CLI.

## Build and use

Build with Go 1.23 or later:

```sh
go build -o gitform ./cmd/gitform
```

In a Git repository, run `gitform register` to create `.gitform/`, add it to the local Git exclude file, and install AI-agent guidance in `AGENTS.md`. Add one YAML declaration per branch under `.gitform/`, then use `gitform validate`. The agent applies ready commits asynchronously. Use `gitform status`, `gitform events --follow`, and `gitform logs` to inspect progress.

Agent lifecycle commands are `gitform agent start`, `gitform agent status`, and `gitform agent stop`. `gitform unregister` stops monitoring a repository without changing its Git history or pull requests. GitHub features require `gh` to be installed and authenticated for the repository.

Declarations and safety constraints are described in [docs/architecture.md](docs/architecture.md) and [docs/agent-instructions.md](docs/agent-instructions.md).

## Design

- [Architecture (Japanese)](docs/architecture.md)
- [C4 and sequence diagrams (Japanese)](docs/diagrams.md)
