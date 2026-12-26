# Gitform

AIエージェントや開発者のための宣言的なGit操作ツール。YAMLでコミット、プッシュ、プルリクエストを宣言し、非同期に実行します。

```text
開発機: CLI → ローカルエージェント → Gitformコントローラー → GitHub
              YAML・コミットを管理      プッシュ・PRを管理
```

CLIとローカルエージェントは作業ツリーがある開発機で動かします。別のサーバーに置くのはコントローラーです。同一ホストでも三つの役割は同じです。

## インストール

Linux amd64・arm64では[リリース](https://github.com/kimata1007/Gitform/releases)から対応するアーカイブと `SHA256SUMS` を取得します。両方があるディレクトリで、例ではamd64のアーカイブを検証してインストールします。arm64ではファイル名を読み替えてください。

```sh
archive=gitform-linux-amd64.tar.gz
grep -F "  $archive" SHA256SUMS | sha256sum -c - &&
  tar -xzf "$archive" &&
  install -d "$HOME/.local/bin" &&
  install -m 755 gitform "$HOME/.local/bin/gitform"
```

`$HOME/.local/bin` を `PATH` に入れてください。ソースからビルドする場合は、使用するリリースタグをチェックアウトし、その `go.mod` が指定するGoツールチェーンで `CGO_ENABLED=0 go build -o gitform ./cmd/gitform` を実行します。ローカルエージェントとコントローラーにはGitも必要です。

## 1. エージェント用トークンを用意する

開発機でエージェントごとにトークンを作ります。`repository` を実際のリポジトリ名に、`expires_at` を将来の日時に置き換えてください。この例では `openssl` と `jq` を使います。

```sh
repository=OWNER/REPO
expires_at=2027-01-31T00:00:00Z
mkdir -p "$HOME/.config/gitform"
token_file="$HOME/.config/gitform/controller.token"
policy_file="$HOME/.config/gitform/agents.json"

(
  umask 077
  set -C
  openssl rand -hex 32 > "$token_file" || exit 1
  digest=$(tr -d '\n' < "$token_file" | openssl dgst -sha256 -r | awk '{print $1}')
  jq -n --arg sha256 "$digest" --arg expires_at "$expires_at" --arg repo "$repository" \
    '[{sha256: $sha256, expires_at: $expires_at, repositories: [$repo]}]' > "$policy_file"
)
```

`controller.token` は開発機で保管し、コントローラーの管理者には照合用の `agents.json` を渡します。すでに設定がある場合は別のファイル名で生成し、既存の配列に新しいレコードを追加します。失効させるときはコントローラー側の配列から該当レコードを削除します。

## 2. サーバーでコントローラーを起動する

GitHub Appを作成し、管理対象だけにインストールします。プッシュには **Contents の読み書き**、PR 操作には **Pull requests の読み書き**、チェックの監視には **Checks の読み取り**が必要です。App ID、Installation ID、GitHubで生成した秘密鍵をコントローラー側に用意します。

```sh
export GITFORM_GITHUB_APP_ID=123456
export GITFORM_GITHUB_APP_INSTALLATION_ID=12345678
export GITFORM_GITHUB_APP_PRIVATE_KEY_FILE=/secure/github-app.private-key.pem
export GITFORM_CONTROLLER_AUTH_FILE=/secure/agents.json

gitform controller serve
```

この例は `127.0.0.1:8444` で HTTP を待ち受けます。開発機と同じホストで使う場合はこのまま進めます。別ホストから使う場合は、HTTPSを受け付けるプロキシからコントローラーに転送し、Authorizationヘッダーを引き継ぎます。コントローラーのHTTPポートへ到達できる範囲はプロキシに限定します。

Kubernetesでは[配布Chart](https://github.com/kimata1007/Gitform/pkgs/container/charts%2Fgitform)でコントローラーを起動できます。プロキシを使う構成では `transport=proxy` を指定し、配置側でHTTPSの入口とバックエンドのアクセス制限を設定します。Chartには永続ボリュームの既存PVC名 `dataClaim`、GitHub Appの既存Secret名 `githubApp.existingSecret`、認証ファイルの既存Secret名 `controllerAuthSecret` を渡します。既定ではGitHub AppのSecretに `app-id`、`installation-id`、`private-key.pem`、認証用Secretに `agents.json` が必要です。

## 3. 開発機でエージェントを起動する

```sh
export GITFORM_CONTROLLER_URL=https://gitform.example.net
export GITFORM_CONTROLLER_TOKEN_FILE="$HOME/.config/gitform/controller.token"

gitform agent start
gitform agent status
cd /path/to/repository
gitform register
```

`GITFORM_CONTROLLER_URL` は実際のHTTPS URLに変更します。同一ホストでは `http://127.0.0.1:8444` を使えます。CLIの認証に使うローカルトークンはエージェントが自動で作ります。登録は引数でパスを複数指定することもできます。

登録後、`.gitform/example.yaml` に宣言を書きます。`files` には実際に変更したファイルを指定し、管理対象のブランチはチェックアウトせず、`pr.base` はリモートの既存ブランチに合わせます。確認してから実行できるよう、例の `pending` を残した状態で検証します。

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

```sh
gitform validate
gitform status
gitform events --follow
```

コミットとプッシュを実行できる状態になったら、それぞれの `state` を `ready` にします。エージェントが宣言を読み直し、コントローラーがプッシュとDraft PRを照合します。停止するときは `gitform agent stop` を実行します。

## 設計

- [アーキテクチャと設定の詳細](docs/architecture.md)
- [アーキテクチャ図](docs/diagrams.md)
