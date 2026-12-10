# Gitform アーキテクチャ

ステータス：初期Go実装あり。実GitHub統合試験とクラッシュ境界の試験は未実施。図は [diagrams.md](diagrams.md) を参照する。

## 目的

Gitformは既存のGitとGitHubに対する宣言的なコントローラーである。AIエージェントや開発者はコードを編集し、YAMLにコミット、Push、PRの望ましい状態を記述する。ローカルのGitform Agentが非同期に操作を実行する。AIの実装をGit操作やネットワーク待ちで中断させないことを目的とする。

## 設計原則

- 宣言されていない操作は実行しない。宣言の削除によって過去の操作を取り消さない。
- YAMLは望ましい状態、Git・GitHubは実状態の正本とする。
- コミットは宣言順に生成し、未準備のコミットを追い越さない。
- コミットやPRの重複作成を禁止する。結果が不明な操作は安全に停止し、確認前に再作成しない。
- Gitform固有のID、Trailer、Notesなどを公開するGit履歴に追加しない。コミットメッセージは宣言された内容を使用する。
- Working Treeや通常のIndexを書き換えず、AIの編集とGit操作を分離する。
- Git標準機能、既存のGit/GitHub認証、外部CIを利用する。
- 一台につき一つの常駐Agentが登録済みの複数リポジトリを管理する。

## 宣言ファイル

リポジトリの .gitform/ 直下にブランチごとに一つのYAMLを配置する。plans/ や archive/ は設けない。Gitのローカル除外設定で通常の追跡対象から外し、Gitform自身も誤ってコミットしないよう検証する。

例（スキーマの細部は実装時に検証する）：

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

初期実装では対象ファイル・Globを明示指定する。AddはCommitに内包する。単一ファイル内部のHunk・シンボル単位の分割や意味的な自動分類は行わない。削除、リネーム、モード変更、シンボリックリンクなどの扱いは検証し、未対応ケースはエラーにする。コミットIDは宣言内で一意で、実行後も変更しない。未知のキー、不正なState、重複ID、同じブランチを管理する複数の有効な宣言はエラーとする。必要なベースRefの指定方法、Globの詳細、Planの識別世代は詳細化対象。

初期実装ではGlobにGoの `filepath.Glob` を使い、パスはリポジトリ相対とする。Globは再帰記法を追加せず、ディレクトリ・symlink・特殊ファイルは拒否する。削除は存在しない明示パスとして表現し、renameはGit Tree上の削除と追加として扱う。管理ブランチが既にあればそのRefを親とし、新規ブランチは現在の `HEAD` を親とする（未作成リポジトリではルートコミット）。管理ブランチがどのWorktreeでもcheckout中ならCommitを拒否する。Plan世代には宣言YAMLのSHA-256を保存し、Commitの不変性は宣言ID・message・filesの指紋で照合する。

未実行のコミットは編集できる。実行済みコミットの内容変更は拒否し、既存履歴の書き換えは行わない。宣言を削除してもGit履歴やPRを削除しない。実行済みの識別情報はSQLiteに保持する。宣言ファイルは完了後も残せる。自動削除・アーカイブ状態は設けない。

## アーキテクチャ

| コンポーネント | 責務 |
| --- | --- |
| Gitform CLI | Agentの起動・停止、リポジトリ登録、状態・イベント取得 |
| Gitform Agent | 常駐、ファイル監視、定期照合、非同期実行、復旧 |
| Plan Loader / Validator | 宣言読み込み、スキーマと対象の検証 |
| Snapshot / Change Extractor | 明示指定されたファイルの取得と固定 |
| Reconciler | 宣言・Git・GitHub・SQLiteの照合と必要な操作の決定 |
| Apply Engine | Commit、Push、PRの実行順序・競合制御 |
| Git Adapter | Git CLIによるオブジェクト・Ref・リモート操作 |
| GitHub Adapter | PR操作、PR・CI・Review状態の取得 |
| State Store | SQLiteによる識別情報・操作ジャーナル・イベント管理 |
| Event Publisher | CLIへの状態・イベント提供 |

モジュールは論理的な責務分割であり、別々の常駐プロセスを要求しない。

## Reconciliation

Agentはファイル変更通知と定期的な再走査を併用し、登録済みリポジトリの宣言を検証する。Git・GitHubの現在の状態とSQLiteの対応情報を照合し、Commit → Push → PRの順に必要な操作のみ実行する。

コミットは配列先頭から処理し、既に確定したコミットを認識してスキップする。最初のpendingまたはエラーで後続のコミットを停止する。Pushがreadyなら確定済みの先頭部分をPushできる。ただし不整合や結果不明の場合は依存する操作も停止する。PR作成には有効なリモートheadが必要。未宣言のPushをPR作成のために暗黙実行しない。

リポジトリ間の処理は並列化し、同じGit共通ディレクトリを共有するWorktreeを含むリポジトリ内の書き込みは直列化する。外部Git操作との競合は期待SHAを用いたRef更新で検知する。

## CommitとSnapshot

通常の git add / git commit に相当する処理を、既存のGit plumbingを使って分離実行する。

1. 宣言のバイト列と対象ファイルの内容・存在・モードを取得し、固定する。
2. 取得中の変更を再検証する。変更を検知した場合は再取得または延期する。
3. GIT_INDEX_FILE で一時Indexを指定し、git read-tree で期待する親CommitのTreeを読み込む。
4. git hash-object / git update-index などで取得済みの変更を反映し、git write-tree でTreeを生成する。
5. git commit-tree でコミットを作成する。Author等は既存Git設定に従い、宣言パスのclean filterと `commit.gpgsign` を尊重する。Gitformは `pre-commit`・`prepare-commit-msg`・`commit-msg`・`post-commit` hookを一時Indexに対して安全に実行できないため、該当hookが有効ならCommitを拒否する。管理用Trailerは追加しない。
6. SQLiteに予定SHAと期待する旧Refを永続化してから、git update-ref の比較付き原子的更新でRefを更新する。
7. Gitの実状態を確認し、SQLiteに完了を記録する。

独自の分散トランザクションは設けない。SQLiteの標準トランザクションとGitの原子的Ref更新を使用する。一時Indexは通常IndexやWorking Treeを変更しないが、チェックアウト中のブランチのRefを変更すると通常Indexとの不整合が起こり得る。初期方式として作業ブランチとGitform管理ブランチを分離し、別Worktreeでチェックアウトされている場合も更新を拒否する。ベースと作業ツリーの対応、管理Refの生成、既存staged変更、Gitフィルター・署名・hookとの互換性は実装前に検証する。

ファイルの再検証は複数ファイルの原子的Snapshotを保証するものではない。readyを宣言する前に対象変更を完成させ、取得中の不安定な編集を検出したら保留する。厳密なSnapshot整合性は残る検証事項である。

## Push

Pushは明示的にreadyのときのみ行う。リモートRefを取得して予定SHAとの関係を確認し、通常のFast-forward Pushを行う。Force Push、暗黙のMerge/Rebase、履歴書き換えは初期対象外とする。リモートが先行・分岐した場合は停止して通知する。結果が不明な場合はリモートRefを再確認する。

## GitHub監視とPR管理

GitHub側のPR、リモートRef、CIチェック、Reviewの状態を定期取得する。既存のPRはタイトルではなくRepository ID、head/base、PR ID・番号により識別する。PRタイトル・本文変更は既存PRに反映する。作成前はClosed/Mergedを含め検索し、候補が曖昧なら新規作成しない。

人間がGitHubでPRを閉じた場合は自動Applyを停止し、古い宣言によって勝手に再オープンしない。再オープンは明示的な宣言変更と既存PRの確認を必要とする。Mergedは終端状態とし、再作成しない。ブランチ名再利用時の宣言世代と再オープンの具体条件は詳細化する。

CIの待機・実行中・成功・失敗・キャンセル等、Reviewの承認・変更要求、PRのClose/Mergeを検知し、対象SHAを含むイベントを提供する。CIは起動・管理しない。AIへの通知はCLIによる状態取得・イベント購読を初期方式とし、AI本体への自動注入は対象エージェントの連携方式に依存する。

## SQLiteと障害復旧

マシン単位のSQLiteを使用する。宣言やGit履歴の複製を正本にはせず、識別子の対応付け、操作の復旧、監視状態を保持する。

| 論理テーブル | 保存情報 |
| --- | --- |
| repositories | ローカルパス、Git共通ディレクトリ、外部Repository ID、登録情報 |
| plans | 宣言の識別子・世代、パス、ブランチ、宣言ハッシュ |
| commits | 宣言ID、Commit SHA、Tree SHA、親SHA、実行済み宣言の指紋 |
| pushes | remote、Ref、対象SHA、確認済みリモートSHA |
| pull_requests | Repository ID、PR ID・番号、head/base、確認済み状態 |
| operations | 操作ID、対象、期待する状態、予定SHA、処理段階、結果不明状態 |
| events | CI・Review・PR・実行結果の通知、対象SHA |

テーブルは論理設計であり、SQLスキーマと保存期間は未確定。操作の実行意図を外部副作用より先に永続化し、完了前に停止した場合は再起動時に実状態を照合する。Commitは予定SHAとRef/履歴、PushはリモートRef、PRは保存済みIDとリモート検索で確認する。

PR作成にはSQLiteとGitHubをまたぐ原子的な確定機構がない。応答消失などで成功・失敗を確定できない場合、検索で見つからないだけでは未作成と判断せず、自動再作成を禁止する。確認不能時は停止し、人間の確認を要求する。DB紛失や外部履歴書き換え時も推測で操作を再実行しない。安全性を自動復旧の進行性より優先する。

## Agent・CLI

GoのシングルバイナリをLinux/macOSで提供する。一台につき一つのAgentが常駐し、登録済みリポジトリを監視する。CLIとAgentのローカル通信にはUnix Domain Socketを利用する案とし、所有者限定のアクセスと単一起動を保証する。

| コマンド | 用途 |
| --- | --- |
| gitform agent start | Agent起動 |
| gitform agent stop | Agent停止 |
| gitform agent status | Agent稼働状態 |
| gitform register | 現在のリポジトリを登録し .gitform/ とローカル除外を設定 |
| gitform unregister | 監視解除。履歴・PRは変更しない |
| gitform status | Commit・Push・PR・CIの状態取得 |
| gitform logs | ログ取得 |
| gitform events | イベント取得・購読 |
| gitform validate | YAML検証 |

独立したinitや手動applyは初期必須コマンドとしない。Agentが自動Applyする。AIにはAGENTS.mdで宣言仕様・禁止事項・状態確認方法を伝える。CLI引数、出力形式、AgentのOS別起動管理は詳細化する。

## 技術スタック・セキュリティ

| 項目 | 方針 |
| --- | --- |
| 言語 / OS | Go / Linux・macOS |
| 宣言 | YAML |
| 監視 | fsnotifyと定期走査 |
| DB | SQLite |
| Git / GitHub | Git CLI / GitHub API |
| CLI通信 | Unix Domain Socket（採用案） |
| 認証 | 既存Git・GitHub認証 |
| 配布 | シングルバイナリ |
| ログ | 構造化ログ |

SQLite・ソケット等の保存先はOSのユーザーデータ規約に従う。独自の認証情報ストアは設けない。宣言は登録されたリポジトリの範囲でのみ操作し、パス逸脱、任意コマンド実行、未許可リモートへの転送、管理ファイルや機密情報の誤コミットを防ぐ。認証情報をログに出さない。Gitコマンドは引数配列で起動する。

## テスト戦略

- YAMLスキーマ・State・省略時の無操作・順序保証の単体テスト。
- 一時Gitリポジトリで、選択的コミット、通常IndexとWorking Treeの非変更、Ref競合、削除・リネームを検証。
- 同一宣言の繰り返し、コミット確定・Push・PR作成の各境界で強制停止し、重複が発生しないことを検証。
- GitHub APIのモックで、応答消失、レート制限、Close/Merge、PRタイトル変更、CI結果、外部変更を検証。
- 複数リポジトリの並行処理、編集中のファイル変更、Linux/macOSの互換性を検証。
- 実GitHubとの統合試験は専用テストリポジトリで実施する。

非機能要件の定量目標は保留する。特にSnapshot整合性、作業ブランチ分離、識別世代、PR作成結果不明時の復旧、SQLiteのスキーマと耐久性は実装・検証前の詳細設計事項である。
