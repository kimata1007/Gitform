# Gitform

Gitform turns YAML declarations into local Git commits, explicit fast-forward pushes, and GitHub pull requests. A per-user agent watches registered repositories and reconciles declarations asynchronously.

## Requirements

- Go 1.27.5 or the toolchain pinned in `go.mod`
- Git
- GitHub operations: `gh` installed and authenticated with access to the declared remote
- Linux or macOS

## Build

```sh
go build -trimpath -o gitform ./cmd/gitform
```

The SQLite driver is pure Go. CI also cross-builds Linux and macOS binaries for amd64 and arm64 with `CGO_ENABLED=0`.

## Quick start

From a Git repository, run:

```sh
gitform register
```

This creates `.gitform/`, adds it to the repository's local Git exclude file, and appends Gitform guidance to `AGENTS.md`. Create a `.yaml` declaration under `.gitform/`, then run `gitform validate`. Mark a commit `ready` only after its selected files are final. Set `push.state: ready` to permit a push; a PR declaration also requires an explicit ready push.

```yaml
version: 1
branch: codex/docs-update
commits:
  - id: docs
    state: ready
    message: "docs: update usage"
    files:
      - README.md
push:
  state: ready
  remote: origin
pr:
  state: draft
  title: "Update usage docs"
  base: main
  body: "Document the current workflow."
```

Use `gitform status --json`, `gitform events --json --follow` (optionally `--after ID`), and `gitform logs` to inspect progress. `gitform agent start`, `gitform agent status`, and `gitform agent stop` control the per-user agent. `gitform unregister` waits for an active repository operation to settle, then stops monitoring without undoing completed commits, pushes, or pull requests.

## Safety and limits

Gitform creates commits from immutable file snapshots using a temporary index and compare-and-swap ref updates. It does not modify the regular index or worktree, force-push, merge/rebase, or infer undeclared operations. A completed commit declaration is immutable. When an external result cannot be confirmed, Gitform records an unresolved operation and pauses for inspection instead of blindly repeating it.

GitHub access uses go-github REST APIs and GraphQL only for draft state transitions. Authentication reuses `gh auth token`; tokens are not stored by Gitform. GitHub behavior is covered by HTTP mocks, but this repository has not yet run a live integration test against a dedicated GitHub repository.

See [the architecture and declaration contract](docs/architecture.md), [AI agent instructions](docs/agent-instructions.md), and [the component diagrams](docs/diagrams.md).

## Go formatting and linting

Run `git ls-files -z -- '*.go' | xargs -0 -r gofmt -w` to format tracked Go files, and `golangci-lint run` (v2.16.0) to check standard lint rules. CI checks gofmt, lint, vet and tests. The Auto format workflow commits gofmt-only changes to same-repository PR branches without force-pushing. Fork PRs are check-only. The optional repository secret `FORMAT_PUSH_TOKEN` can provide a narrowly scoped bot token with contents write access for triggering fresh PR checks. The default GitHub token may suppress or require approval for follow-up workflow runs. No automatic semantic lint fixes are applied.
