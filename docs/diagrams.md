# Gitformのアーキテクチャ図

[architecture.md](architecture.md) と一体で管理する。C4モデルでシステムの構成を示し、配置図、シーケンス図、状態遷移図で動作を補足する。

## C4 Level 1: System Context

```mermaid
C4Context
title Level 1: Gitform
Person(user, "Developer", "実装指示・レビュー")
System_Ext(ai, "AI Agent", "コード編集・YAML宣言")
System(gitform, "Gitform", "宣言的・非同期Git操作")
System_Ext(git, "Local Git", "コミット・ブランチ・オブジェクト")
System_Ext(github, "GitHub", "Git履歴・PR・Review・CI状態")
System_Ext(ci, "External CI", "ビルド・テストの実行")
Rel(user, ai, "実装指示")
Rel(ai, gitform, "宣言の記述・状態取得")
Rel(user, gitform, "登録・状態確認")
Rel(gitform, git, "コミット生成・Ref操作")
Rel(gitform, github, "Push・PR操作・状態監視")
Rel(user, github, "レビュー・Close・Merge")
Rel(github, ci, "既存のCI連携")
```

GitformはCIを実行・管理しない。GitHub側から結果を取得する。


## C4 Level 2: Container View

```mermaid
C4Container
title Level 2: Gitform
Person(user, "開発者")
System_Ext(ai, "AIエージェント")
System_Ext(github, "GitHub")
Container_Ext(git, "ローカルGit", "Git CLI", "コミット・参照")
ContainerDb_Ext(worktree, "作業ツリー", "Filesystem")
System_Boundary(gitform, "Gitform") {
    Container(cli, "CLI", "Go", "登録・状態確認")
    Container(agent, "Local Agent", "Go", "宣言監視・コミット作成")
    Container(controller, "Controller", "Go", "プッシュ・PR管理・監視")
    ContainerDb(plans, "宣言ファイル", "YAML")
    ContainerDb(ldb, "ローカル操作記録", "SQLite")
    ContainerDb(cdb, "リモート操作記録", "SQLite")
    ContainerDb(objects, "Gitオブジェクト", "Git")
}
Rel(user, cli, "登録・状態確認")
Rel(ai, worktree, "編集")
Rel(ai, plans, "宣言")
Rel(ai, cli, "状態確認")
Rel(cli, agent, "管理操作", "ループバックHTTP / トークン")
Rel(agent, plans, "読み込み")
Rel(agent, worktree, "ファイル取得")
Rel(agent, git, "コミット・参照更新")
Rel(agent, ldb, "操作記録")
Rel(agent, controller, "宣言・Gitオブジェクト", "同一ホストはHTTP、別ホストはHTTPS / トークン")
Rel(controller, agent, "状態・イベント")
Rel(controller, cdb, "操作記録")
Rel(controller, objects, "オブジェクト保持")
Rel(controller, github, "プッシュ・PR操作・監視")
```

## C4 Level 3: Local Agent

```mermaid
C4Component
title Level 3: Local Agent
Container(cli, "CLI", "Go")
Container(controller, "Controller", "Go")
ContainerDb(plans, "宣言", "YAML")
ContainerDb(worktree, "作業ツリー", "Filesystem")
ContainerDb(db, "操作記録", "SQLite")
Container(git, "ローカルGit", "Git CLI")
Container_Boundary(agent, "Local Agent") {
    Component(api, "HTTPS API", "Go", "CLI受付")
    Component(registry, "Repository Registry", "Go", "登録管理")
    Component(watcher, "Plan Watcher", "Go", "定期走査")
    Component(loader, "Plan Loader / Validator", "Go", "宣言検証")
    Component(snapshot, "Snapshot / Change Extractor", "Go", "ファイル取得・再検証")
    Component(reconciler, "Reconciler", "Go", "状態照合")
    Component(apply, "Apply Engine", "Go", "コミット・排他・復旧")
    Component(ga, "Git Adapter", "Go", "一時インデックス・参照更新")
    Component(store, "State Repository", "Go", "操作記録")
    Component(events, "Event Publisher", "Go", "状態・イベント提供")
    Component(remote, "Controller Client", "Go", "宣言・オブジェクト転送と状態取得")
}
Rel(cli, api, "管理操作")
Rel(api, registry, "登録・解除")
Rel(api, events, "状態取得")
Rel(registry, store, "登録情報")
Rel(registry, watcher, "監視対象")
Rel(watcher, loader, "定期走査")
Rel(loader, plans, "読み込み")
Rel(loader, reconciler, "検証済み宣言")
Rel(reconciler, ga, "Git状態取得")
Rel(reconciler, remote, "停止条件確認")
Rel(reconciler, store, "実行履歴")
Rel(reconciler, apply, "操作判断")
Rel(apply, snapshot, "対象取得")
Rel(snapshot, worktree, "読み込み・再検証")
Rel(apply, ga, "コミット")
Rel(ga, git, "Git操作")
Rel(apply, store, "操作意図・結果")
Rel(apply, remote, "Gitオブジェクト・宣言")
Rel(remote, controller, "通信")
Rel(remote, events, "リモート状態")
Rel(apply, events, "実行結果")
Rel(events, store, "イベント保存")
Rel(store, db, "永続化")
```

## C4 Level 3: Controller

```mermaid
C4Component
title Level 3: Controller
Container(agent, "Local Agent", "Go")
Container(adminCLI, "ローカル環境の発行コマンド", "Gitform CLI")
ContainerDb(policy, "コントローラー認証ポリシー", "JSON")
System_Ext(github, "GitHub")
ContainerDb(db, "操作記録", "SQLite")
ContainerDb(objects, "Gitオブジェクト", "Git")
Container_Boundary(controller, "Controller") {
    Component(credential, "Agent Authentication", "Go", "APIキーと有効期限を検証")
    Component(api, "HTTPS API", "Go", "宣言・オブジェクト受付")
    Component(reconciler, "Reconciler", "Go", "状態照合")
    Component(apply, "Apply Engine", "Go", "プッシュ・PR操作・復旧")
    Component(monitor, "Monitor", "Go", "CI・レビュー・PR監視")
    Component(ga, "Git Adapter", "Go", "Gitオブジェクト・プッシュ")
    Component(gha, "GitHub Adapter", "Go", "PR操作・状態取得")
    Component(auth, "GitHub App Authentication", "Go", "トークン管理")
    Component(store, "State Repository", "Go", "操作記録")
    Component(events, "Event Publisher", "Go", "状態・イベント提供")
}
Rel(agent, api, "APIキー、宣言・オブジェクト・状態取得")
Rel(adminCLI, policy, "照合用ハッシュと期限を生成して渡す")
Rel(api, credential, "APIキーの検証")
Rel(credential, policy, "認証ポリシーの読み取り")
Rel(api, ga, "オブジェクト受信")
Rel(api, reconciler, "宣言")
Rel(api, events, "状態取得")
Rel(reconciler, store, "実行履歴")
Rel(reconciler, gha, "PR状態確認")
Rel(reconciler, apply, "操作判断")
Rel(apply, ga, "プッシュ")
Rel(apply, gha, "PR操作")
Rel(apply, store, "操作意図・結果")
Rel(monitor, gha, "状態取得")
Rel(monitor, events, "状態変化")
Rel(apply, events, "実行結果")
Rel(events, store, "イベント保存")
Rel(store, db, "永続化")
Rel(ga, objects, "Git操作")
Rel(ga, auth, "Git HTTPS認証")
Rel(gha, auth, "API認証")
Rel(ga, github, "プッシュ")
Rel(gha, github, "API操作")
```

## 配置構成

### 同一ホスト

```mermaid
flowchart TB
    subgraph H["ローカル環境（Linux）"]
        W["作業ツリー・YAML"] --> L["ローカルエージェント"]
        CLI --> L
        L --- LD[("SQLite")]
        L <-->|"localhost"| C["コントローラー"]
        C --- CD[("SQLite")]
        C --- O[("Gitオブジェクト")]
    end
    C --> G["GitHub"]
```

### 別ホスト

```mermaid
flowchart TB
    subgraph H["ローカル環境（Linux）"]
        W["作業ツリー・YAML"] --> L["ローカルエージェント"]
        CLI -->|"ループバックHTTP・ローカルトークン"| L
        L --- LD[("SQLite")]
    end
    subgraph R["サーバー"]
        P["配置側のHTTPSプロキシ"]
        P -->|"制限された経路でHTTP・トークンを転送"| C["コントローラー"]
        C --- CD[("SQLite")]
        C --- O[("Gitオブジェクト")]
    end
    L -->|"HTTPS・エージェント用トークン"| P
    C -->|"HTTPS・GitHub App認証"| G["GitHub"]
```

コントローラーが直接HTTPSを受け付ける配置では、エージェントはプロキシを介さずコントローラーへ接続する。

どちらの配置でもコントローラーは作業ツリーを直接参照しない。共有ストレージや絶対パスの一致は不要である。


## シーケンス: 登録と監視開始

```mermaid
sequenceDiagram
    actor U as 開発者
    participant C as CLI
    participant A as Local Agent
    participant D as SQLite
    participant F as リポジトリ
    U->>C: gitform register [repository-path ...]
    loop 指定された各パス（省略時は現在地）
        C->>A: 絶対パスを送信して登録
        A->>F: Gitルートと共通ディレクトリ確認
        A->>F: .gitform作成・ローカル除外設定
        A->>D: 登録情報を永続化
        A-->>C: 登録結果
    end
    C-->>U: 成功した登録とエラーを表示
    A->>F: 登録済みリポジトリを定期走査
```

## シーケンス: 宣言と非同期コミット

```mermaid
sequenceDiagram
    participant AI as AIエージェント
    participant F as 作業ツリー・YAML
    participant A as Local Agent
    participant C as Controller
    participant D as SQLite
    participant G as ローカルGit
    AI->>F: コード編集・pendingを宣言
    A->>F: 宣言取得
    A->>A: コミットを保留
    AI->>F: 対象変更完成・readyへ変更
    par AIの実装
        AI->>F: 後続の実装を継続
    and Gitformの非同期処理
        A->>C: 停止条件確認
        C-->>A: 状態
        opt 操作可能
            A->>D: 操作意図を永続化
            A->>F: 対象ファイル取得・再検証
            A->>G: 一時インデックス・コミット生成
            G-->>A: 予定SHA
            A->>F: 対象を再検証
            A->>D: 予定SHA・旧参照を永続化
            A->>G: 期待する旧SHAで参照更新
            A->>D: 完了記録
        end
    end
```

## シーケンス: 順次コミット・プッシュ・PR

```mermaid
sequenceDiagram
    participant U as 開発者・AI
    participant L as ローカルエージェント
    participant C as コントローラー
    participant G as GitHub
    U->>L: YAMLで操作を宣言
    L->>C: checkでリポジトリの識別情報と宣言を送信
    opt 旧構成のPRの識別情報がある
        L->>C: 保存済みPRの識別情報を送信
        C->>G: PRの同一性を確認して監視を引き継ぐ
    end
    C->>G: PR・リモートの状態を確認
    C-->>L: 操作可否と状態
    alt 操作可能かつコミットがready
        L->>L: 操作意図を記録
        L->>L: 一時インデックスでコミットを作成
        L->>L: 予定SHAを記録し、対象を再検証して参照を更新
        L->>L: 完了を記録
        opt プッシュがready
            L->>C: baseで転送基準を照会
            C->>G: 対象ブランチ・PRベース・HEADを順に確認
            C-->>L: 基準SHA
            L->>L: 利用可能な基準履歴を除いてpackを作成
        end
        L->>C: applyで確定済みSHA・Git pack・宣言を送信
        opt プッシュがready
            C->>G: 基準履歴を取得
            C->>C: 一時bareリポジトリでpackを検証
            C->>C: 操作意図を記録
            C->>G: ファストフォワードでプッシュ
            C->>G: リモートの参照を確認
            C->>C: 結果を記録
            opt PRが宣言され作成条件を満たす
                C->>G: 既存PRを検索
                C->>C: 操作意図を記録
                C->>G: PRを作成または更新
                C->>C: 結果を記録
            end
        end
    else 停止条件あり・状態不明・未準備
        L->>L: 処理を保留
    end
    C-->>L: 状態・イベント
```

## シーケンス: GitHub状態監視と通知

```mermaid
sequenceDiagram
    participant L as ローカルエージェント
    participant C as コントローラー
    participant G as GitHub
    loop 5分間隔の監視
        C->>G: PRの状態と識別情報を取得
        C->>C: 対象を照合し、PRの状態とイベントを同じSQLiteトランザクションで記録
        C->>G: CI・レビュー・参照の状態を取得
        G-->>C: 状態
        C->>C: 状態とイベントを記録
        C-->>L: 状態・イベントのページと続きの有無を返す
    end
    Note over C,G: API利用枠が尽きた場合はリセット時刻まで要求を保留
    L->>C: コミット前に停止条件を確認
    alt PRが閉じられた・マージ済み・確認不能
        C-->>L: 停止または保留
        L->>L: 追加コミットを停止
    else 操作可能
        C-->>L: 操作可否を返す
    end
```


## シーケンス: 障害復旧

```mermaid
sequenceDiagram
    participant A as Local Agent
    participant L as ローカルSQLite
    participant G as ローカルGit
    participant C as Controller
    participant D as コントローラーSQLite
    participant GH as GitHub
    C->>D: PR作成意図を永続化
    C->>GH: PR作成要求
    Note over C,GH: 応答消失・停止
    A->>L: 再起動後に未確定操作取得
    A->>G: 予定SHA・参照を照合
    C->>D: 再起動後に未確定操作取得
    C->>GH: 対応PR・リモート参照を照合
    alt 実行済みと確認
        C->>D: 完了を記録
    else 結果不明
        C->>D: 結果不明として保持
        C->>C: 再作成せず停止
    end
    C-->>A: 状態・イベント
```

PR作成の応答が失われた場合は、検索で見つからないことだけを根拠に再作成しない。

## 状態遷移: YAMLの宣言

```mermaid
stateDiagram-v2
    state "Commit / Push" as CP {
        state "pending" as Pending
        state "ready" as Ready
        Pending --> Ready: 実行を許可
        Ready --> Pending: 以後の実行を保留
    }
    state "PR desired state" as PR {
        state "draft" as Draft
        state "open" as Open
        state "closed" as Closed
        Draft --> Open: 通常PRを希望
        Open --> Draft: Draft PRを希望
        Draft --> Closed: Closeを希望
        Open --> Closed: Closeを希望
        Closed --> Open: 明示的な再オープン要求
        Closed --> Draft: 明示的な再オープン要求
    }
```

これは望ましい状態の変更を表す。実行済みCommitの取り消しは行わない。GitHubのMergedは実状態の終端であり、YAMLにmergedを追加しない。再オープンは設計書に定めた条件に従う。

## 保証範囲

- 未宣言の操作・Force Push・公開履歴の書き換えは行わない。
- Gitform固有の管理用IDをコミットや公開履歴に追加しない。
- 独自VCSや分散トランザクションを設けない。
- Snapshot整合性、作業ブランチ分離、PRの識別と復旧は実装時の検証対象。
- C4図の表示はMermaidの対応状況に依存する。[Mermaid C4 diagrams](https://mermaid.js.org/syntax/c4.html)

