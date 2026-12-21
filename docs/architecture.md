# Gitform アーキテクチャ

ステータス：Linux/macOS向けのGo実装と自動テストがある。GitHubのHTTPモック、旧SQLite DB移行、Git Ref更新、宣言Snapshotのテストを含む。専用GitHubリポジトリを使うライブ統合試験は未実施。図は [diagrams.md](diagrams.md) を参照する。

## 目的

Gitformは既存のGitとGitHubに対する宣言的なコントローラーである。AIエージェントや開発者はコードを編集し、YAMLにコミット、Push、PRの望ましい状態を記述する。登録先のGitform Agentが非同期に操作を実行する。AIの実装をGit操作やネットワーク待ちで中断させないことを目的とする。

## 次期アーキテクチャ：Local Agent / Remote Controller（設計方針・未実装）

### 課題と背景

現行のAgentはCommit、Push、PR管理を一つのプロセスで実行する。CLIが別ホストのAgentに接続する場合、CLIは作業ディレクトリの絶対パスを送り、Agentは自身のファイルシステムでそのパスを参照する。このため、すべての操作をリモートサーバーに集約するには、未コミットの変更、宣言YAML、Gitメタデータを含む各開発環境のリポジトリを同じ絶対パスで共有する必要がある。独立した開発マシンやコンテナではこの前提を一般に満たせず、共有ストレージを必須にすることは現実的ではない。

### 決定

ローカルファイルに依存する処理をLocal Agentに、GitHubとの通信を伴う処理をRemote Controllerに分離する。両者は共有ファイルシステムや同一絶対パスを必要としない。

```mermaid
flowchart TD
  A[AI / Developer] --> W[Local Working Tree / YAML]
  W --> L[Local Agent: Commit]
  L -->|Git objects and desired state| R[Remote Controller: Push / PR / CI monitoring]
  R --> G[GitHub]
  R -->|Status and events| L
```

| コンポーネント | 責務 |
| --- | --- |
| Local Agent | ローカルリポジトリの登録、宣言の読み込み・検証、対象ファイル取得、Commit生成、ローカル状態管理 |
| Remote Controller | Gitデータと宣言の受信、Push、PR管理、CI・Review監視、リモート状態管理、GitHub App認証 |

Remote Controllerはローカルの絶対パスを識別子として使用せず、リポジトリ識別子・ブランチ・Commit SHAなどで対象を管理する。必要なGit Objectを受信または取得し、Working Treeを共有せずにPushできる構成とする。GitHub Appの秘密鍵はRemote Controller側に配置する方針とする。

### 未決定事項と対象外

- Git Objectの転送形式、通信API、認証・認可、再送・重複排除、親Commitの同期、両側の状態管理と障害復旧の詳細は別途設計する。
- PRのClose/Mergeによる停止など、現行の安全性と操作順序を分離後も維持する必要がある。
- Snapshot取得時の整合性および確定方式の変更は今回の対象外とする。責務分離だけで複数ファイルの原子的Snapshotが保証されるわけではない。
- 本節は将来の設計方針であり、以下に記載する現行の単一Agent実装、API、デプロイ手順を変更するものではない。

## 設計原則

- 宣言されていない操作は実行しない。宣言の削除によって過去の操作を取り消さない。
- YAMLは望ましい状態、Git・GitHubは実状態の正本とする。
- コミットは宣言順に生成し、未準備のコミットを追い越さない。
- コミットやPRの重複作成を禁止する。結果が不明な操作は安全に停止し、確認前に再作成しない。
- Gitform固有のID、Trailer、Notesなどを公開するGit履歴に追加しない。コミットメッセージは宣言された内容を使用する。
- Working Treeや通常のIndexを書き換えず、AIの編集とGit操作を分離する。
- Git標準機能、GitHub App認証、外部CIを利用する。
- 一つの常駐Agentが登録済みの複数リポジトリを管理する。

## GitHub App認証

Agentは環境変数でApp ID、Installation ID、PEMファイルのパスを受け取る。起動時にPEMを検証し、最初のGitHub操作でインストールトークンを取得する。REST、GraphQL、Git HTTPSは同一の認証インスタンスを使用し、ghinstallationがメモリ内でトークンを再利用・更新する。GitHub.comのGit URLと正規のAPIホストに送信先を限定する。CLIとAgent間の接続には引き続きmTLSを使用する。設定と運用は [installation.md](installation.md) を参照。

## 宣言ファイル

リポジトリの .gitform/ 直下にブランチごとに一つのYAMLを配置する。plans/ や archive/ は設けない。Gitのローカル除外設定で通常の追跡対象から外し、Gitform自身も誤ってコミットしないよう検証する。

例：

```yaml
version: 1
branch: feat/authentication

commits:
  - id: user-model
    state: ready
    message: "feat: add user model"
    files:
      - internal/user/model.go
  - id: authentication
    state: pending
    message: "feat: implement authentication"
    files:
      - internal/auth/auth.go

push:
  state: ready
  remote: origin

pr:
  state: draft
  title: Implement authentication
  base: main
  body: Add authentication.
```

### 宣言の意味

| 項目 | 値 | 意味 |
| --- | --- | --- |
| commits[].state | pending | コミットしない。後続も待機 |
| commits[].state | ready | コミットしてよい |
| push.state | pending | Pushしない |
| push.state | ready | 確定済みコミットをPushしてよい |
| pr.state | draft | Draft PRとして作成・維持 |
| pr.state | open | 通常のPRとして作成・維持 |
| pr.state | closed | 対応する既存PRを閉じる。存在しない場合は作成しない |

各セクションの省略は、その操作を管理しないことを意味する。YAML全体のキー順序は意味を持たない。コミット配列の順序のみ意味を持つ。AgentはYAMLを実行結果で書き換えない。readyは完了ではなく実行の許可である。

対象ファイル・Globを明示指定する。AddはCommitに内包する。単一ファイル内部のHunk・シンボル単位の分割や意味的な自動分類は行わない。削除、リネーム、モード変更、シンボリックリンクなどの扱いは検証し、未対応ケースはエラーにする。コミットIDは宣言内で一意で、実行後も変更しない。未知のキー、不正なState、重複ID、同じブランチを管理する複数の有効な宣言はエラーとする。ベースRefはGitform管理ブランチの親として扱う。

GlobにGoの `filepath.Glob` を使い、パスはリポジトリ相対とする。Globは再帰記法を追加せず、ディレクトリ・symlink・特殊ファイルは拒否する。削除は存在しない明示パスとして表現し、renameはGit Tree上の削除と追加として扱う。管理ブランチが既にあればそのRefを親とし、新規ブランチは現在の `HEAD` を親とする（未作成リポジトリではルートコミット）。管理ブランチがどのWorktreeでもcheckout中ならCommitを拒否する。Plan世代には宣言YAMLのSHA-256を保存し、Commitの不変性は宣言ID・message・filesの指紋で照合する。

未実行のコミットは編集できる。実行済みコミットの内容変更は拒否し、既存履歴の書き換えは行わない。宣言を削除してもGit履歴やPRを削除しない。実行済みの識別情報はSQLiteに保持する。宣言ファイルは完了後も残せる。自動削除・アーカイブ状態は設けない。

## アーキテクチャ

`cmd/gitform` が依存関係を組み立てる。CLI（`internal/cli`）はHTTPSクライアント（`internal/client`）を通じてAgentを呼び出す。AgentではEcho（`internal/adapter/http`）がリクエストを受け付け、登録や状態取得を `internal/application/management` に渡す。通信の型は `internal/api`、環境変数とTLS設定は `internal/config` にまとめる。

`internal/application` は外部操作に必要なインターフェースを定義し、`internal/adapter` 配下のGit・GitHub・ファイルシステム・SQLite実装がそれを満たす。アプリケーション層とドメイン層はCLIやEchoに依存しない。

| コンポーネント | 責務 |
| --- | --- |
| Gitform CLI | Agentの起動・停止、リポジトリ登録、状態・イベント取得 |
| Gitform Agent | 常駐、ファイル監視、定期照合、非同期実行、復旧 |
| Plan Loader / Validator | 宣言読み込み、スキーマと対象の検証 |
| Snapshot / Change Extractor | 明示指定されたファイルの取得と固定 |
| Reconciler | 宣言・Git・GitHub・SQLiteの照合と必要な操作の決定 |
| Apply Engine | Commit、Push、PRの実行順序・競合制御 |
| Git Adapter | Git CLIによるオブジェクト・Ref・リモート操作 |
| GitHub Adapter | go-github REST APIによるPR操作、GraphQLによるDraft切替、PR・CI・Review状態の取得 |
| State Store | SQLiteによる識別情報・操作ジャーナル・イベント管理 |
| Event Publisher | CLIへの状態・イベント提供 |

モジュールは論理的な責務分割であり、別々の常駐プロセスを要求しない。

## Reconciliation

Agentはファイル変更通知と定期的な再走査を併用し、登録済みリポジトリの宣言を検証する。Git・GitHubの現在の状態とSQLiteの対応情報を照合し、Commit → Push → PRの順に必要な操作のみ実行する。

コミットは配列先頭から処理し、既に確定したコミットを認識してスキップする。最初のpendingまたはエラーで後続のコミットを停止する。Pushがreadyなら確定済みの先頭部分をPushできる。ただし不整合や結果不明の場合は依存する操作も停止する。PR作成には有効なリモートheadが必要。未宣言のPushをPR作成のために暗黙実行しない。

リポジトリ間の処理は並列化し、同じGit共通ディレクトリを共有するWorktreeを含むリポジトリ内の書き込みは直列化する。外部Git操作との競合は期待SHAを用いたRef更新で検知する。Reconciliationの失敗は指数Backoff（15秒から最大5分）で再試行し、宣言ファイル変更時は即時に再走査する。unregisterは同じGit共通ディレクトリの操作ロックを取得してから登録解除する。

## CommitとSnapshot

通常の git add / git commit に相当する処理を、既存のGit plumbingを使って分離実行する。

1. 宣言のバイト列と対象ファイルの内容・存在・モードを取得し、固定する。
2. 取得中の変更を再検証する。変更を検知した場合は再取得または延期する。
3. GIT_INDEX_FILE で一時Indexを指定し、git read-tree で期待する親CommitのTreeを読み込む。
4. git hash-object / git update-index などで取得済みの変更を反映し、git write-tree でTreeを生成する。
5. git commit-tree でコミットを作成する。Author等は既存Git設定に従い、宣言パスのclean filterと `commit.gpgsign` を尊重する。Gitformは `pre-commit`・`prepare-commit-msg`・`commit-msg`・`post-commit` hookを一時Indexに対して安全に実行できないため、該当hookが有効ならCommitを拒否する。管理用Trailerは追加しない。
6. SQLiteに予定SHAと期待する旧Refを永続化してから、git update-ref の比較付き原子的更新でRefを更新する。
7. Gitの実状態を確認し、SQLiteに完了を記録する。

独自の分散トランザクションは設けない。SQLiteの標準トランザクションとGitの原子的Ref更新を使用する。一時Indexは通常IndexやWorking Treeを変更しない。Gitformが管理するRefを別Worktreeでcheckout中の場合は更新を拒否する。コミット対象は宣言で指定した内容から一時Indexに作り、既存のstaged変更は取り込まない。Gitフィルターと署名設定を利用し、安全に扱えないhookが有効ならCommitを拒否する。

ファイルの再検証は複数ファイルの原子的Snapshotを保証するものではない。readyを宣言する前に対象変更を完成させ、取得中の不安定な編集を検出したら保留する。厳密なSnapshot整合性は残る検証事項である。

## Push

Pushは明示的にreadyのときのみ行う。リモートRefを取得して予定SHAとの関係を確認し、通常のFast-forward Pushを行う。Force Push、暗黙のMerge/Rebase、履歴書き換えは初期対象外とする。リモートが先行・分岐した場合は停止して通知する。結果が不明な場合はリモートRefを再確認する。

## GitHub監視とPR管理

GitHub側のPR、リモートRef、CIチェック、Reviewの状態を定期取得する。GitHub操作にはgo-githubを使い、GitHub Appのインストールトークンを使用する。既存のPRはタイトルではなくRepository ID、head/base、head repository ID、PR node ID・番号により識別する。PR検索は全stateをページングする。PRタイトル・本文変更は既存PRに反映する。作成前はClosed/Mergedを含め検索し、候補が曖昧なら新規作成しない。

人間がGitHubでPRを閉じた場合は自動Applyを停止し、Commit・Pushの前にその状態を照合する。PR宣言を削除しても保存済みPRを監視し、Closed/Mergedなら追加のCommit・Pushを行わない。古い宣言によって勝手に再オープンしない。再オープンは保存済みPRの一致確認に加えて、宣言が明示的にclosedからopen/draftへ変わった場合に限る。Mergedは終端状態とし、再作成しない。

CIの待機・実行中・成功・失敗・キャンセル等、Reviewの承認・変更要求、PRのClose/Mergeを検知し、対象SHAを含むイベントを提供する。CIは起動・管理しない。AIへの通知はCLIによる状態取得・イベント購読を初期方式とし、AI本体への自動注入は対象エージェントの連携方式に依存する。

## SQLiteと障害復旧

Agentの実行ユーザーごとのSQLiteを使用する。宣言やGit履歴の複製を正本にはせず、識別子の対応付け、操作の復旧、監視状態を保持する。

| 論理テーブル | 保存情報 |
| --- | --- |
| repositories | ローカルパス、Git共通ディレクトリ、外部Repository ID、登録情報 |
| plans | 宣言の識別子・世代、パス、ブランチ、宣言ハッシュ |
| commits | 宣言ID、Commit SHA、Tree SHA、親SHA、実行済み宣言の指紋 |
| pushes | remote、Ref、対象SHA、確認済みリモートSHA |
| pull_requests | Repository ID、PR ID・番号、head/base、確認済み状態 |
| operations | 操作ID、対象、期待する状態、予定SHA、処理段階、結果不明状態 |
| events | CI・Review・PR・実行結果の通知、対象SHA |

SQLiteはバージョン付きスキーマを使用し、旧データベースの登録・Commit・PR情報を移行する。操作の実行意図を外部副作用より先に永続化し、完了前に停止した場合は再起動時に実状態を照合する。Commitは予定SHAとRef/履歴、PushはリモートRef、PRは保存済みIDとリモート検索で確認する。解決できない操作はunknownとして保持し、重複する副作用を避けるため停止する。

PR作成にはSQLiteとGitHubをまたぐ原子的な確定機構がない。応答消失などで成功・失敗を確定できない場合、検索で見つからないだけでは未作成と判断せず、自動再作成を禁止する。確認不能時は停止し、人間の確認を要求する。DB紛失や外部履歴書き換え時も推測で操作を再実行しない。安全性を自動復旧の進行性より優先する。

## Agent・CLI

CLIとAgentは同じGoバイナリから別プロセスとして動作する。Agentはユーザー設定ディレクトリ内の `gitform/agent.lock` を排他ロックし、同じロックファイルを使うサーバーの多重起動を防ぐ。

### HTTPS APIと認証

Agentの既定の待受先は `0.0.0.0:8443`、CLIの既定の接続先は `https://localhost:8443`。待受先は `GITFORM_HOST` と `GITFORM_PORT` で変更できる。CLIも既定URLのポートに `GITFORM_PORT` を使う。別のホストに接続する場合は `GITFORM_API_URL` を指定する。

ローカル接続を含め、TLS 1.3以上の相互認証（mTLS）を必須とする。CLIはサーバー証明書と接続先のホスト名を検証し、Agentはクライアント証明書を検証する。**認証された全クライアントにAgentの停止を含む管理権限がある。** クライアント証明書には専用CAを使い、発行先を管理者に限定する。Git・GitHubの認証情報はAgent側で別途用意する。

- `GET /health` はmTLSで認証したクライアントからの疎通確認に使う。
- `POST /api/v1/{action}` はJSONで要求を受け付ける。操作はURLで決まり、本文は最大1 MiBで、未知のフィールドや複数のJSON値を拒否する。
- `register`、`unregister`、`validate`、`status`、`events` では、CLIが現在の作業ディレクトリの絶対パスを送る。Agentは自身のファイルシステム上でそのパスを参照する。別ホストやコンテナで動かす場合は、同じリポジトリを同じ絶対パスで共有する。

証明書の環境変数とHelmの構成は [HTTPSデプロイ手順](https-deployment.md) を参照する。Helmでは単一レプリカで運用し、TLS用Secretと、状態保存用・リポジトリ用のPVCを用意する。

### コマンド

| コマンド | 用途 |
| --- | --- |
| gitform agent serve | HTTPSサーバーと監視処理をフォアグラウンドで実行 |
| gitform agent start | 接続を確認し、必要に応じてローカルAgentを起動 |
| gitform agent stop | Agent停止 |
| gitform agent status | pingで稼働を確認。通信・認証エラーでも stopped と表示 |
| gitform register | 現在のリポジトリを登録し .gitform/ とローカル除外を設定 |
| gitform unregister | 監視解除。履歴・PRは変更しない |
| gitform status [--json] | Commit・Push・PR・CIの状態取得 |
| gitform logs | APIで取得できない場合はCLI側の agent.log を参照。リモートAgentのログはサーバー出力で確認 |
| gitform events [--json] [--follow] [--after ID] | JSON Linesでイベントを取得。--follow は前回の最大IDより後のイベントを1秒間隔で照会 |
| gitform validate | YAML検証 |

`agent start` と `register` は最初に `ping` で接続を確認する。`GITFORM_API_URL` が未設定で接続に失敗した場合は、ローカルで `agent serve` をバックグラウンド起動する。URLを明示した場合は接続先を起動せず、疎通確認の失敗をエラーとして返す。登録後はAgentが宣言を監視し、自動でApplyする。

## 技術スタック・セキュリティ

| 項目 | 方針 |
| --- | --- |
| 言語 / OS | Go / Linux・macOS |
| 宣言 | YAML |
| 監視 | fsnotifyと定期走査 |
| DB | SQLite |
| Git / GitHub | Git CLI / GitHub API |
| CLI通信 | HTTPS / JSON（Echo、mTLS） |
| 認証 | 既存Git・GitHub認証 |
| 配布 | シングルバイナリ、Dockerfile、Helmチャート |
| ログ | 構造化ログ |

SQLiteはOSのユーザー設定ディレクトリ配下の `gitform/state.db` に保存する。独自の認証情報ストアは設けない。宣言は登録されたリポジトリの範囲でのみ操作し、パス逸脱、任意コマンド実行、未許可リモートへの転送、管理ファイルや機密情報の誤コミットを防ぐ。認証情報をログに出さない。Gitコマンドは引数配列で起動する。

## テスト戦略

- YAMLスキーマ・State・省略時の無操作・順序保証の単体テスト。
- 一時Gitリポジトリで、選択的コミット、通常IndexとWorking Treeの非変更、Ref競合、削除・リネームを検証。
- 同一宣言の繰り返し、コミット確定・Push・PR作成の各境界で強制停止し、重複が発生しないことを検証。
- GitHub APIのモックで、応答消失、レート制限、Close/Merge、PRタイトル変更、CI結果、外部変更を検証。
- 複数リポジトリの並行処理、編集中のファイル変更、Linux/macOSの互換性を検証。
- 実GitHubとの統合試験は専用テストリポジトリで実施する。

非機能要件の定量目標は定めていない。ファイルの再検証は複数ファイル同時の原子的Snapshotを保証しない。専用GitHubリポジトリを用いたライブ統合試験も未実施のため、実運用前に実環境でPR作成・更新・Draft切替・CloseとCI/Review監視を確認する。
