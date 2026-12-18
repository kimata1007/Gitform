# Gitform アーキテクチャ図

[architecture.md](architecture.md) に記載したCLIとAgentの構成と主要な処理順を示す。ComponentはAgent内の論理モジュールであり、独立したサービスではない。ライブGitHub統合試験は未実施。矢印は原則として操作・通信・依存の方向を示す。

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
Person(user, "Developer", "登録・状態確認")
System_Ext(ai, "AI Agent", "コード・宣言の編集")
System_Ext(github, "GitHub", "Remote Git・PR・CI・Review")
Container_Ext(git, "Local Git", "Git CLI / .git", "オブジェクト・Ref・通常Index")
ContainerDb_Ext(worktree, "Working Tree", "Filesystem", "編集中のソースコード")
System_Boundary(gitform, "Gitform") {
    Container(cli, "Gitform CLI", "Go", "Agent管理・登録・状態とイベント取得")
    Container(agent, "Gitform Agent", "Go", "常駐監視・Reconciliation・Apply・復旧")
    ContainerDb(plans, "YAML Declarations", "Filesystem", ".gitform/*.yaml・望ましい状態")
    ContainerDb(db, "State Store", "SQLite", "識別子の対応・操作ジャーナル・イベント")
}
Rel(user, cli, "起動・登録・状態確認")
Rel(ai, worktree, "コード編集")
Rel(ai, plans, "ブランチごとの宣言")
Rel(ai, cli, "状態確認・イベント購読")
Rel(cli, agent, "管理API", "HTTPS / mTLS")
Rel(agent, plans, "読み込み・監視")
Rel(agent, worktree, "対象ファイル取得・固定")
Rel(agent, db, "操作意図・対応情報・結果を永続化")
Rel(agent, git, "一時Index・Commit・Ref操作")
Rel(git, github, "Fast-forward Push")
Rel(agent, github, "PR操作・CI等の状態取得", "GitHub API / GitHub App")
```

一つのAgentが複数の登録済みリポジトリを管理する。YAMLはGit管理外。SQLiteは実状態の正本ではない。

## C4 Level 3: Gitform Agent

```mermaid
C4Component
title Level 3: Gitform Agent
Container(cli, "Gitform CLI", "Go", "状態・登録・イベント")
ContainerDb(plans, "YAML Declarations", "Filesystem", "望ましい状態")
ContainerDb(worktree, "Working Tree", "Filesystem", "編集中のソース")
ContainerDb(db, "State Store", "SQLite", "対応情報・操作ジャーナル・イベント")
System_Ext(github, "GitHub", "Remote・PR・CI・Review")
Container(git, "Local Git", "Git CLI", "オブジェクト・Ref")
Container_Boundary(agent, "Gitform Agent") {
    Component(api, "HTTPS API", "Echo", "CLI要求受付")
    Component(registry, "Repository Registry", "Go", "監視対象管理")
    Component(watcher, "Plan Watcher", "Go / fsnotify", "変更通知・定期走査")
    Component(loader, "Plan Loader / Validator", "Go / YAML", "宣言解析・検証")
    Component(snapshot, "Snapshot / Change Extractor", "Go", "ファイル取得・固定・再検証")
    Component(reconciler, "Reconciler", "Go", "望ましい状態と実状態の照合")
    Component(apply, "Apply Engine", "Go", "順序制御・排他・障害復旧")
    Component(ga, "Git Adapter", "Go / Git CLI", "一時Index・Commit・Ref・Push")
    Component(gha, "GitHub Adapter", "Go / HTTPS", "PR操作・リモート状態監視")
    Component(auth, "GitHub App Authentication", "ghinstallation", "インストールトークンを操作時に発行しメモリ内で再利用")
    Component(store, "State Repository", "Go / SQL", "対応情報・操作意図・結果")
    Component(events, "Event Publisher", "Go", "状態・イベント通知")
}
Rel(cli, api, "HTTPS / mTLS")
Rel(api, registry, "登録・解除")
Rel(api, events, "状態・イベント取得")
Rel(registry, store, "登録情報")
Rel(registry, watcher, "監視対象")
Rel(watcher, plans, "変更検知")
Rel(watcher, loader, "再照合要求")
Rel(loader, plans, "宣言取得")
Rel(loader, reconciler, "検証済み宣言")
Rel(reconciler, ga, "Git実状態の取得")
Rel(reconciler, gha, "GitHub実状態の取得")
Rel(gha, auth, "REST / GraphQL認証")
Rel(ga, auth, "Git HTTPS認証")
Rel(reconciler, store, "実行履歴と対応情報")
Rel(reconciler, apply, "必要な操作")
Rel(apply, snapshot, "対象コンテンツ取得")
Rel(snapshot, worktree, "読み込み・再検証")
Rel(apply, store, "実行意図・結果の永続化")
Rel(apply, ga, "Commit・Push")
Rel(apply, gha, "PR作成・更新・Close")
Rel(ga, git, "Git標準操作")
Rel(gha, github, "PR・CI・Review・Ref取得とPR操作")
Rel(store, db, "SQLiteトランザクション")
Rel(reconciler, events, "状態変化")
Rel(apply, events, "実行結果")
Rel(events, store, "イベント保存")
```

各Componentは同一Agent内の論理モジュール。個別のプロセスやマイクロサービスを要求しない。

## Deployment View: Linux / macOS（同一ホストの例）

```mermaid
flowchart TB
    subgraph Host["開発マシン（Linux / macOS）"]
        AI["AI Agent"]
        CLI["Gitform CLI"]
        A["Gitform Agent（1常駐プロセス）"]
        DB[("SQLite")]
        subgraph R1["登録リポジトリ A"]
            W1["Working Tree"]
            Y1[".gitform/*.yaml"]
            G1[(".git / Git objects")]
        end
        subgraph R2["登録リポジトリ B"]
            W2["Working Tree"]
            Y2[".gitform/*.yaml"]
            G2[(".git / Git objects")]
        end
        AI --> W1
        AI --> Y1
        AI --> CLI
        CLI -->|"HTTPS / mTLS"| A
        A --> DB
        A -->|"取得・監視"| W1
        A --> Y1
        A --> G1
        A -->|"取得・監視"| W2
        A --> Y2
        A --> G2
    end
    GH["GitHub"]
    A -->|"API / 状態監視"| GH
    G1 -->|"Git Push"| GH
    G2 -->|"Git Push"| GH
```

異なるリポジトリは並列に処理する。同じGit共通ディレクトリへの書き込みは直列化する。

## シーケンス: 登録と監視開始

```mermaid
sequenceDiagram
    actor U as Developer
    participant C as Gitform CLI
    participant A as Gitform Agent
    participant D as SQLite
    participant F as Repository
    U->>C: gitform register
    C->>A: POST /api/v1/ping（起動済みの場合）
    A-->>C: running
    C->>A: POST /api/v1/register（作業ディレクトリの絶対パス）
    A->>F: Gitルートと共通ディレクトリ確認
    A->>F: .gitform作成・ローカル除外設定
    A->>D: 登録情報を永続化
    A->>F: 初回走査・監視開始
    A-->>C: 登録結果
    C-->>U: 結果表示
```

## シーケンス: 宣言と非同期Commit

```mermaid
sequenceDiagram
    participant AI as AI Agent
    participant F as Working Tree / YAML
    participant A as Gitform Agent
    participant D as SQLite
    participant G as Local Git
    AI->>F: コード編集・commit.stateをpendingで記述
    A->>F: 宣言取得
    A->>A: pendingのためCommitしない
    AI->>F: 対象変更完成・readyへ変更
    par AIの実装
        AI->>F: 後続の実装を継続
    and Gitformの非同期処理
        A->>F: 宣言・対象ファイル取得と再検証
        A->>D: 既存の対応情報を取得
        A->>G: 現在のRef・履歴確認
        A->>G: 一時Index・Tree・Commit生成
        G-->>A: 予定Commit SHA
        A->>D: 予定SHA・旧Ref・操作意図を永続化
        A->>G: 期待する旧SHAでupdate-ref
        G-->>A: Ref更新結果
        A->>D: 実状態確認・完了記録
    end
```

AIは対象ファイルの完成後にreadyを宣言する。Snapshot取得時の再検証は完全な複数ファイルの原子的Snapshotを保証しない。通常IndexとWorking Treeは書き換えず、Gitform管理ブランチがどのWorktreeでもcheckout中なら更新を拒否する。

## シーケンス: 順次Commit・Push・PR

```mermaid
sequenceDiagram
    participant A as Gitform Agent
    participant D as SQLite
    participant G as Local Git
    participant GH as GitHub
    A->>D: 宣言IDと実行済みSHAを取得
    opt 保存済みPRがある
        A->>GH: 保存済みPR IDの状態を取得
        alt PRがClosedまたはMerged
            A->>A: Commit・Pushを停止
        else PRがOpen
            A->>A: Reconciliationを続行
        end
    end
    A->>G: Gitの実状態を照合
    loop 宣言順のコミット
        alt readyかつ未実行
            A->>G: コミット生成・安全なRef更新
            A->>D: 実行結果を記録
        else 既に実行済み
            A->>A: 重複生成しない
        else pendingまたはエラー
            A->>A: 後続コミットを停止
        end
    end
    opt push.stateがreadyかつ安全に進行可能
        A->>GH: リモートRef確認
        A->>D: Push対象SHAを永続化
        A->>G: Fast-forward Push
        G->>GH: Gitオブジェクト・Ref転送
        A->>GH: リモートSHA再確認
        A->>D: Push結果記録
    end
    opt prが宣言され実行可能
        A->>GH: 保存済みID・head/base・全状態のPR照合
        alt 既存PRあり
            A->>GH: 必要な状態・タイトル・本文のみ更新
        else 未作成が確認済みかつdraftまたはopen
            A->>D: 作成意図を永続化
            A->>GH: PR作成
            GH-->>A: PR ID・番号
            A->>D: PR対応情報を永続化
        else closed・Merged・結果不明
            A->>A: 新規作成しない
        end
    end
```

pendingを追い越さない。確定済みの先頭部分だけをPushできる。宣言のないPush・PR操作は行わない。図のCommit生成は前節の安全な手順を使用する。

## シーケンス: GitHub状態監視とAIへの通知

```mermaid
sequenceDiagram
    participant A as Gitform Agent
    participant GH as GitHub
    participant D as SQLite
    participant C as Gitform CLI
    participant AI as AI Agent
    AI->>C: gitform events
    C->>A: イベント購読
    loop 定期監視
        A->>GH: PR・Review・CI・Ref状態取得
        GH-->>A: PR状態・対象SHA・CI結果
        opt 状態変化
            A->>D: 状態とイベントを永続化
            A-->>C: 変更イベント
            C-->>AI: CI結果・Close・Merge等
        end
        opt 外部CloseまたはMerge
            A->>A: 自動Apply停止・再作成禁止
        end
    end
```

CLI経由で取得・購読する方式を示す。AI本体への自動通知は別途連携が必要。GitHub側で閉じられたPRを古い宣言で勝手に再オープンしない。

## シーケンス: 障害復旧

```mermaid
sequenceDiagram
    participant A as Gitform Agent
    participant D as SQLite
    participant G as Local Git
    participant GH as GitHub
    A->>D: 操作意図を永続化
    A->>GH: PR作成要求
    Note over A,GH: 応答消失・Agent停止
    A->>D: 再起動後に未確定操作取得
    A->>G: 予定Commit SHA・Refを照合
    A->>GH: 対応PR・リモートRefを照合
    alt 一意に実行済みと確認
        A->>D: 対応情報・完了を記録
    else 成功・失敗が確定不能
        A->>D: 結果不明として保持
        A->>A: 再作成せず停止・確認要求
    end
```

SQLiteとGitHubの間に分散トランザクションはない。PR作成結果が不明で検索結果が空の場合も、自動再作成しない。安全性を優先する。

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

これは望ましい状態の変更を表す。実行済みCommitの取り消しは行わない。GitHubのMergedは実状態の終端であり、YAMLにmergedを追加しない。Close後の再オープン条件は詳細化する。

## 保証範囲

- 未宣言の操作・Force Push・公開履歴の書き換えは行わない。
- Gitform固有の管理用IDをコミットや公開履歴に追加しない。
- 独自VCSや分散トランザクションを設けない。
- Snapshot整合性、作業ブランチ分離、PRの識別と復旧は実装時の検証対象。
- C4図の表示はMermaidの対応状況に依存する。[Mermaid C4 diagrams](https://mermaid.js.org/syntax/c4.html)
