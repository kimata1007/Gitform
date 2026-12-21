# AGENTS.md

## バージョン管理

- リポジトリで使用する言語処理系、依存ライブラリ、開発ツール、リンター、フォーマッター、CI/CDツールなどは、原則として最新の安定版を採用する。
- 新規導入・更新時は公式リリース情報を確認し、最新の安定版であることを確認する。互換性などの理由で最新安定版を採用できない場合は、その理由を明記する。
- 使用するバージョンは再現可能な形で固定する。言語やパッケージ管理ツールの標準機構（ロックファイル等）で実際に使用されるバージョンが十分に固定されている場合は、それを利用し、追加の固定設定や独自のバージョン管理ファイルは設けない。固定が不足する場合に限り、明示的なバージョン指定やSHA固定などで補う。latest、可変タグ、ブランチ名、バージョン範囲などによる未固定の暗黙的な更新には依存しない。
- GitHub Actionsの `uses:` は、公式リリースに対応する完全な40文字のコミットSHAで固定する。対応するリリースバージョンをコメントに記載する。
- バージョンやSHAを推測で記述しない。公式のリリース・タグ・コミットを確認し、対応関係を検証する。
- 更新時は関連する固定バージョン、ロックファイル、チェックサムを整合させ、利用可能なCI・テストで検証する。

## Repository contribution rules

- Keep the project on the latest stable Go release recorded in `go.mod` and use the pinned `toolchain` directive.
- Keep dependencies flowing inward: `domain` has no adapter imports; `application` defines consumer-owned ports; adapters implement those ports; `cmd/gitform` is the composition root.
- Keep reconciliation decisions separate from apply side effects and remote monitoring.
- Do not write to the checked-out worktree or normal Git index. Git commits must use a temporary index, and ref updates must use compare-and-swap.
- Never force-push, infer undeclared operations, retry an uncertain PR create, or reopen a PR unless the declaration changed from `closed` to `open` or `draft`.
- Persist operation intent before external effects, persist planned commit SHAs before ref changes, and propagate every storage error.
- Use contexts for Git/GitHub/process work. Do not log tokens, credential-bearing URLs, or secret contents.
- Keep YAML strict, reject unsafe paths and symlinks, and verify snapshots immediately before updating refs.
- Add tests for new behavior and failure boundaries. Run `gofmt`, `go vet ./...`, `go test -race ./...`, and CGO-disabled builds for Linux and macOS architectures before changing CI claims.
- Keep `docs/architecture.md` and `docs/diagrams.md` consistent. Update both in the same change whenever architecture changes. Distinguish the design specification from implementation status; do not claim unverified behavior is implemented.

## Go coding style

- Follow the Google Go Style Guide and Go Code Review Comments.
- Format Go source with gofumpt and goimports via `golangci-lint fmt`.
- Write non-empty function and method bodies on multiple lines, including simple getters. Keep empty bodies concise.
- Group standard-library imports separately from other imports; use goimports to manage imports.
- Run `golangci-lint run`, `go vet ./...`, and `go test -race ./...` before submitting changes.

## Architecture

- Use hexagonal architecture and idiomatic Go. HTTP and CLI are inbound adapters; Git, GitHub, filesystem and SQLite are outbound adapters.
- Keep Echo in internal/adapter/http, HTTPS client in internal/client, environment and TLS configuration in internal/config, and API wire types in internal/api.
- Keep application and domain independent of HTTP, CLI and concrete adapters. Assemble dependencies in cmd/gitform.
- Prefer cohesive packages, explicit dependencies, KISS and YAGNI. Do not introduce IPC or socket-based transport.
