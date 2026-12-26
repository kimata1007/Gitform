# Gitform

AIエージェントや開発者のための宣言的なGit操作ツール。YAMLでコミット、プッシュ、プルリクエストを宣言し、非同期に実行します。

```text
開発機: CLI → ローカルエージェント → Gitformコントローラー → GitHub
              YAML・コミットを管理      プッシュ・PRを管理
```

CLIとローカルエージェントは作業ツリーがある開発機で動かします。別のサーバーに置くのはコントローラーです。同一ホストでも三つの役割は同じです。

## インストール

GoとGitを用意し、開発機でインストールします。コントローラーをバイナリで起動するサーバーでも同じコマンドを使います。

```sh
go install github.com/kimata1007/gitform/cmd/gitform@v0.0.4
```

インストール先は `GOBIN`、未設定なら `$(go env GOPATH)/bin` です。そのディレクトリを `PATH` に追加してください。Kubernetesにコントローラーを置く場合は、以下のHelm構成がコンテナイメージを使います。

## 1. エージェント用トークンを用意する

開発機からコントローラーに接続するための秘密文字列を、エージェントごとに一つ作ります。使うファイルは二つです。ファイル名と置き場所は例で、各プロセスが読むファイルを環境変数で指定します。

| ファイル | 置く場所 | 中身 |
| --- | --- | --- |
| `controller.token` | 開発機。例は `~/.config/gitform/controller.token` | エージェントが送る秘密トークン |
| `agents.json` | コントローラーを動かすサーバー | トークンの照合用ハッシュ、有効期限、許可するGitHubリポジトリ |

まず開発機でトークンを作ります。以下は新規作成用で、同じ名前のファイルがある場合は上書きしません。

```sh
mkdir -p "$HOME/.config/gitform"
token_file="$HOME/.config/gitform/controller.token"
(umask 077; set -C; openssl rand -hex 32 > "$token_file")
```

次に、同じ端末でトークン末尾の改行を除いてSHA-256を計算します。表示される先頭の64桁が、次のJSONに入れる値です。

```sh
tr -d '\n' < "$token_file" | openssl dgst -sha256 -r
```

サーバー側に `agents.json` を作り、次の値を設定します。Kubernetesではこのファイルを認証用Secretの `agents.json` キーに入れます。

```json
[
  {
    "sha256": "<上で得た64桁のハッシュ>",
    "expires_at": "2027-01-31T00:00:00Z",
    "repositories": ["octocat/example"]
  }
]
```

- `expires_at` はこのトークンの利用を打ち切る日時です。実際の運用に合わせて将来の日時をRFC 3339形式で指定します。有効期限は必須で、期限を過ぎるとコントローラーが接続を拒否します。
- `repositories` はGitHubのリポジトリ名です。たとえば `https://github.com/octocat/example` なら `octocat/example` を指定します。このトークンで操作できるリポジトリの一覧です。

開発機の `controller.token` は秘密のまま保管します。コントローラーの管理者が受け取るのはハッシュと許可設定です。既存の `agents.json` があれば、配列に新しいレコードを追加します。期限を待たずに失効させる場合は、対応するレコードを削除します。

## 2. サーバーでコントローラーを起動する

GitHub Appを作成し、管理対象だけにインストールします。プッシュには **Contents の読み書き**、PR 操作には **Pull requests の読み書き**、チェックの監視には **Checks の読み取り**が必要です。App ID、Installation ID、GitHubで生成した秘密鍵をコントローラー側に用意します。

```sh
export GITFORM_GITHUB_APP_ID=123456
export GITFORM_GITHUB_APP_INSTALLATION_ID=12345678
export GITFORM_GITHUB_APP_PRIVATE_KEY_FILE=/secure/github-app.private-key.pem
export GITFORM_CONTROLLER_AUTH_FILE=/secure/agents.json

gitform controller serve
```

App ID と Installation ID は自身の値に置き換え、二つのファイルパスはサーバー上の実際のファイルを指定します。

この例は `127.0.0.1:8444` で HTTP を待ち受けます。開発機と同じホストで使う場合はこのまま進めます。別ホストから使う場合は、HTTPSを受け付けるプロキシからコントローラーに転送し、Authorizationヘッダーを引き継ぎます。コントローラーのHTTPポートへ到達できる範囲はプロキシに限定します。

Kubernetesでは[配布Chart](https://github.com/kimata1007/Gitform/pkgs/container/charts%2Fgitform)でコントローラーを起動できます。プロキシを使う構成では `transport=proxy` を指定し、配置側でHTTPSの入口とバックエンドのアクセス制限を設定します。Chartには永続ボリュームの既存PVC名 `dataClaim`、GitHub Appの既存Secret名 `githubApp.existingSecret`、認証ファイルの既存Secret名 `controllerAuthSecret` を渡します。既定ではGitHub AppのSecretに `app-id`、`installation-id`、`private-key.pem`、認証用Secretに `agents.json` が必要です。

## 3. 開発機でエージェントを起動する

```sh
export GITFORM_CONTROLLER_URL=https://gitform.example.net
export GITFORM_CONTROLLER_TOKEN_FILE="$HOME/.config/gitform/controller.token"

gitform agent start
gitform agent status
gitform register /path/to/repository
```

`GITFORM_CONTROLLER_URL` は実際のHTTPS URLに変更します。同一ホストでは `http://127.0.0.1:8444` を使えます。CLIの認証に使うローカルトークンはエージェントが自動で作ります。それぞれの環境変数は開発機で設定します。

`gitform register /path/to/repository` は、エージェントが監視するローカルのGit作業ツリーを指定します。エージェントはこのディレクトリの変更や `.gitform/` の宣言を読み取るため、パスを指定すればどのディレクトリからでも登録できます。複数パスを一度に指定でき、引数を省略すると現在のリポジトリを登録します。

登録後、対象リポジトリ内の `.gitform/example.yaml` に宣言を書きます。`files` には実際に変更したファイルを指定し、管理対象のブランチはチェックアウトせず、`pr.base` はリモートの既存ブランチに合わせます。確認してから実行できるよう、例の `pending` を残した状態で検証します。

```yaml
version: 1
branch: gitform/example
commits:
  - id: update-readme
    state: pending
    message: "docs: update README"
    files:
      - README.md
push:
  state: pending
  remote: origin
pr:
  state: draft
  title: Update README
  base: main
```

以下の確認コマンドは対象にしたいリポジトリで実行します。

```sh
cd /path/to/repository
gitform validate
gitform status
gitform events --follow
```

コミットとプッシュを実行できる状態になったら、それぞれの `state` を `ready` にします。エージェントが宣言を読み直し、コントローラーがプッシュとDraft PRを照合します。停止するときは `gitform agent stop` を実行します。

## 設計

- [アーキテクチャと設定の詳細](docs/architecture.md)
- [アーキテクチャ図](docs/diagrams.md)
