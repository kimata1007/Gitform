# Gitformのアーキテクチャ図

[アーキテクチャ設計書](architecture.md) と一体で管理する。設計を変更する際は、対応する図も同じ変更で更新する。図は処理の責務と順序を示すものであり、通信APIの詳細を規定するものではない。

## システム全体

```mermaid
flowchart LR
    U["開発者・AIエージェント"] --> W["作業ツリー・YAML"]
    U --> CLI["CLI"]
    CLI --> L["ローカルエージェント"]
    W --> L
    L -->|"Gitオブジェクト・宣言"| C["コントローラー"]
    C -->|"状態・イベント"| L
    C -->|"プッシュ・PR操作・状態取得"| G["GitHub"]
    G --- CI["外部CI"]
```

## 配置構成

### 同一ホスト

```mermaid
flowchart TB
    subgraph H["開発マシン"]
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
    subgraph H["開発マシン"]
        W["作業ツリー・YAML"] --> L["ローカルエージェント"]
        CLI --> L
        L --- LD[("SQLite")]
    end
    subgraph R["サーバー"]
        C["コントローラー"] --- CD[("SQLite")]
        C --- O[("Gitオブジェクト")]
    end
    L <-->|"HTTPS / mTLS"| C
    C --> G["GitHub"]
```

どちらの配置でもコントローラーは作業ツリーを直接参照しない。共有ストレージや絶対パスの一致は不要である。

## 内部構成

```mermaid
flowchart TB
    subgraph L["ローカルエージェント"]
        LA["CLI受付・宣言監視"] --> LR["状態照合・操作判断"]
        LR --> LC["コミット作成"]
        LC --> LG["Gitアダプター"]
        LC --> LF["ファイルシステムアダプター"]
        LR --> LS["操作記録"]
        LC --> LS
    end
    subgraph C["コントローラー"]
        CA["通信受付"] --> CR["状態照合・操作判断"]
        CR --> CP["プッシュ・PR管理"]
        CR --> CM["CI・レビュー監視"]
        CP --> CG["Git・GitHubアダプター"]
        CM --> CG
        CR --> CS["操作記録"]
        CP --> CS
        CG --> AUTH["GitHub App認証"]
    end
    LR <-->|"宣言・Gitオブジェクト・状態"| CA
```

## コミットからプルリクエストまで

```mermaid
sequenceDiagram
    participant U as 開発者・AI
    participant L as ローカルエージェント
    participant C as コントローラー
    participant G as GitHub
    U->>L: YAMLで操作を宣言
    L->>C: 宣言と対象の情報を送信
    C->>G: PR・リモートの状態を確認
    C-->>L: 操作可否と状態
    alt 操作可能かつコミットがready
        L->>L: 操作意図を記録
        L->>L: 一時インデックスでコミットを作成
        L->>L: 予定SHAを記録し参照を更新
        L->>L: 完了を記録
        L->>C: Gitオブジェクトと宣言を送信
        opt プッシュがready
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

## GitHubの状態監視

```mermaid
sequenceDiagram
    participant L as ローカルエージェント
    participant C as コントローラー
    participant G as GitHub
    loop 定期監視
        C->>G: PR・CI・レビュー・参照の状態を取得
        G-->>C: 状態
        C->>C: 状態とイベントを記録
        C-->>L: 状態・イベントを提供
    end
    L->>C: コミット前に停止条件を確認
    alt PRが閉じられた・マージ済み・確認不能
        C-->>L: 停止または保留
        L->>L: 追加コミットを停止
    else 操作可能
        C-->>L: 操作可否を返す
    end
```

## 障害復旧

```mermaid
flowchart TD
    A["再起動・通信障害"] --> B["永続化した操作記録を取得"]
    B --> C["GitまたはGitHubの状態を照合"]
    C --> D{"操作結果を確定できるか"}
    D -->|"完了済み"| E["完了を記録"]
    D -->|"副作用がないと確認"| F["再試行を判断"]
    D -->|"結果不明"| G["処理を停止し人による確認を求める"]
```

PR作成の応答が失われた場合は、検索で見つからないことだけを根拠に再作成しない。通信の再送や重複排除の具体的な方式は設計書に従って別途定める。
