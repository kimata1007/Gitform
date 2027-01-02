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
- Add tests for new behavior and failure boundaries. Run `gofmt`, `go vet ./...`, `go test -race ./...`, and CGO-disabled builds for Linux architectures before changing CI claims.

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

## ドキュメント管理

- 設計ドキュメントは `docs/architecture.md` と `docs/diagrams.md` の2ファイルに限定する。別の設計書、導入手順書、エージェント向け指示書を追加しない。
- リポジトリ内で作業するエージェントへの指示はルートの `AGENTS.md` に集約する。
- 設計や仕様を変更する際は、設計書と図を同じ変更で更新し、常に最新の設計と整合させる。変更箇所以外にも矛盾がないか文書全体を確認する。
- 設計書には決定した設計と、その理解に必要な設計理由を記載する。変更の経緯や検討過程を追記していく形式にはしない。古い記述や図は最新の内容に置き換え、不要になった記述は削除する。
- 「次期」「旧構成」「変更後」などの時系列に依存した見出しで設計を併記しない。未決定事項は確定した仕様と区別し、未実装の機能を実装済みと説明しない。
- 日本語の文書は直訳調を避け、自然で明確な技術文書として記述する。

- `docs/diagrams.md` はMermaidのC4モデル（Level 1: System Context、Level 2: Container、Level 3: Component）、配置図、シーケンス図、状態遷移図を維持する。設計変更に合わせて図の内容を更新するが、明示的な指示なしに図の種類、設計手法、既存の図の対象範囲を変更・削除したり、汎用フローチャートで置き換えたりしない。

## Gitform を使った開発

AI エージェントと開発者は、コードの設計・編集・検証に集中してください。変更をステージングし、コミットし、プッシュして PR を作る手順は、宣言に沿って機械的に処理できます。このリポジトリでは、その処理を Gitform に任せます。

開発作業の一環として Git コマンドを実行したり、GitHub を直接操作したりせず、今回の変更をどう届けるかを `.gitform/` の YAML マニフェストに書いてください。Gitform は指定されたファイルからコミットを作り、宣言されたプッシュと PR 操作を非同期で進めます。

### 作業を始める

渡された作業ディレクトリでそのまま編集してください。Gitform のためにブランチを切り替えたり、新しい worktree を作ったりする必要はありません。実行環境が linked worktree を用意している場合は、そのディレクトリで `gitform register .` を実行し、そこにある `.gitform/` にマニフェストを書いてください。

依頼から、コード変更、コミット、プッシュ、PR 作成のどこまでが必要かを確認してください。コミット先や PR のマージ先など、実行結果を左右する情報が依頼やリポジトリの指示から判断できない場合は、その点をユーザーに確認してください。

### マニフェストを書く

- 今回の変更に含めるファイルを明示してください。無関係なファイルや `.gitform/` 自体をコミット対象に含めないでください。
- コミット先には、どの worktree でもチェックアウトされていないブランチを指定してください。別の作業が使っているマニフェストやブランチを引き継ぐ場合は、ユーザーに確認してください。
- 作業中のコミットとプッシュは `pending` にしてください。編集と必要なローカル検証が済んだら、`gitform validate` でマニフェストを確認し、依頼された操作をエージェント自身が `ready` にしてください。ユーザーに `ready` の切り替えを任せる必要はありません。
- PR が依頼されている場合は、実行に移す段階で `pr` を追加し、タイトル、マージ先、必要な状態を指定してください。たとえば Draft PR なら `state: draft` を指定します。
- 実行済みのコミット宣言は書き換えず、追加の変更は新しいコミットとして宣言してください。同じファイルに別の作業の変更が混ざり、今回の変更だけを安全に切り分けられない場合は、`ready` にする前に確認してください。

コミット、プッシュ、Draft PR まで依頼されている場合の例です。ブランチ名、ファイル、メッセージ、PR のマージ先は実際の作業に合わせてください。

```yaml
version: 1
branch: feat/example
commits:
  - id: update-example
    state: ready
    message: "feat: update example"
    files:
      - src/example.go
push:
  state: ready
  remote: origin
pr:
  state: draft
  title: Update example
  base: main
```

### 開発を続ける

マニフェストを用意したら、次の開発作業に進んでください。PR の作成や CI の完了を待つために開発を止めたり、GitHub に繰り返し問い合わせたりする必要はありません。結果が必要なときは `gitform status` や `gitform events` で確認し、完了した操作と待機中の操作を区別して伝えてください。

Gitform がエラーや結果不明を報告したら、Git や GitHub の直接操作でやり直さず、状況をユーザーに伝えてください。使い捨ての worktree で作業している場合は、Gitform が依頼された操作を完了するまで worktree を残してください。

## コミットと PR の単位

- コミットは一つの意図を持つ、レビューと revert がしやすい意味のある単位に分ける。無関係な変更をまとめず、それぞれの変更内容がコミットメッセージから分かるようにする。
- PR も目的ごとに小さく分け、各コミットと PR 全体を個別にレビューしやすくする。独立して revert できる範囲を意識し、変更を細かく分けるために関連する実装、テスト、必要な文書の整合性を損なわない。
