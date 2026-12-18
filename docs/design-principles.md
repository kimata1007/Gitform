# 設計・実装原則

Gitformは軽量なヘキサゴナルアーキテクチャ（Ports and Adapters）を採用し、宣言的Reconciliationを中核とする。同一Goプロセス内の責務分離であり、マイクロサービス化や機械的な多層化は行わない。

## 依存方向

- Domain: 宣言、識別子、状態、不変条件。Git CLI、HTTP、SQLite、Cobraに依存しない。
- Application: Observe / Compare / Apply / Verify / Persist。利用側で必要最小限のInterfaceを定義する。
- Adapter: Git、GitHub、SQLite、Filesystemの具体実装。外部I/O、型変換、エラー分類を担当する。
- Driving Adapter: CLI、IPC、Watcher、Scheduler。Applicationを呼び出し、判断規則を重複実装しない。
- Composition Root: mainまたは起動用モジュールで依存関係を組み立てる。循環依存は禁止する。

Reconcilerは望ましい状態と観測状態から必要な操作を決定する。Apply Engineは操作意図の永続化、実行、結果照合、復旧を担当する。GitHub監視はApplyの成否に依存させない。具体的なディレクトリ分割は必要性に応じて行い、不要なInterfaceやラッパーを増やさない。

## 安全性

- 未宣言の操作を実行しない。Force Push、公開履歴の書き換え、Gitform固有のTrailerは禁止する。
- 同じ宣言を何度処理してもコミット・PRを重複作成しない。副作用前に操作意図と必要な識別子を保存する。
- Git/GitHubを実状態の正本とする。SQLiteの関連更新は標準トランザクションで原子的に確定する。
- 確実に副作用がない失敗は再試行できる。結果不明の操作は実状態を確認し、特定不能なら停止する。
- GitHub Repository ID、PR ID、head/base、Commit SHAを照合する。タイトルを識別子にしない。
- 外部Close/Mergeを観測し、以後の自動操作を停止する。明示的再開の規則を守る。
- 通常IndexとWorking Treeを変更しない。固定したSnapshotと期待旧Refを用いる。
- Close/Mergeの観測はCommit/Pushの判断前に行う。Closed/Mergedの既存PRには宣言削除後も追加Commit/Pushしない。

## Go実装規約

- CLIにはCobraを利用し、引数検証、help、終了コードを統一する。実際の処理をApplicationへ委譲する。
- context.ContextをI/O、外部コマンド、監視処理に伝播し、タイムアウトとキャンセルを設定する。
- Reconciliation失敗は指数Backoffで再試行し、宣言変更通知では再走査を早める。
- errors.Is / errors.Asと型付きエラーを利用し、重要な永続化エラーを無視しない。
- 名前付き型・定数で状態と操作種別を表現する。SQL接続はStore内部に閉じ込める。
- 構造化ログと型付きイベントを使用する。機械向けJSON出力を提供する。
- 依存関係は最新安定版を公式情報で確認し、標準の固定・ロック機構を優先する。GitHub Actionsは完全なSHAで固定する。
- Linux/macOS向けの単一バイナリを維持する。外部Gitを使用し、Git HTTPSとGitHub APIの認証はGitHub Appに統一する。

## 検証

判断規則は外部システムなしのtable-driven test、Adapterは実Gitや一時SQLite、GitHub APIモックで検証する。操作境界での強制停止・復旧、重複防止、外部変更、競合、Agent単一起動を統合テストする。Go format、lint、build、test、race testをCIで確認する。各変更に関連テストを含める。Snapshotの完全な原子性やネットワークをまたぐexactly-onceは保証できる範囲を明示する。

参照: [アーキテクチャ](architecture.md)、[図](diagrams.md)。
