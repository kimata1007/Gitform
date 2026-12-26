# Gitform

AIエージェントや開発者のための宣言的なGit操作ツール。YAMLでコミット、プッシュ、プルリクエストを宣言し、非同期に実行します。

```text
ローカル環境: CLI → ローカルエージェント → Gitformコントローラー → GitHub
              YAML・コミットを管理      プッシュ・PRを管理
```

CLIとローカルエージェントは作業ツリーがあるローカル環境で動かします。別のサーバーに置くのはコントローラーです。同一ホストでも三つの役割は同じです。

## インストール

GoとGitを用意し、ローカル環境でインストールします。コントローラーをバイナリで起動するサーバーでも同じコマンドを使います。

```sh
go install github.com/kimata1007/gitform/cmd/gitform@f38c9b82e1109d15dc3f878aca070246c7d24f2a
```

以下の手順にはエージェントとコントローラーの両方で、新しいトークン形式に対応したバージョンが必要です。上のコマンドは発行機能を含むコミットを指定しています。

インストール先は `GOBIN`、未設定なら `$(go env GOPATH)/bin` です。そのディレクトリを `PATH` に追加してください。Kubernetesにコントローラーを置く場合は、以下のHelm構成がコンテナイメージを使います。

## 1. エージェント用トークンを用意する

エージェントを動かすローカル環境で実行します。

```sh
gitform agent token create
```

コマンドが二つのファイルを作り、それぞれのパスを表示します。

| ファイル | 用途 |
| --- | --- |
| `controller.token` | ローカル環境に置いたまま、エージェントがそのまま使う秘密キー |
| `agents.json` | コントローラーに渡す照合用の設定 |

キーはエージェント1台につき一つです。ローカルで監視するリポジトリは後で `gitform register` に指定します。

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

この例は `127.0.0.1:8444` で HTTP を待ち受けます。ローカル環境と同じホストで使う場合はこのまま進めます。別ホストから使う場合は、HTTPSを受け付けるプロキシからコントローラーに転送し、Authorizationヘッダーを引き継ぎます。コントローラーのHTTPポートへ到達できる範囲はプロキシに限定します。

Kubernetesでは[配布Chart](https://github.com/kimata1007/Gitform/pkgs/container/charts%2Fgitform)でコントローラーを起動できます。プロキシを使う構成では `transport=proxy` を指定し、配置側でHTTPSの入口とバックエンドのアクセス制限を設定します。Chartには永続ボリュームの既存PVC名 `dataClaim`、GitHub Appの既存Secret名 `githubApp.existingSecret`、認証ファイルの既存Secret名 `controllerAuthSecret` を渡します。既定ではGitHub AppのSecretに `app-id`、`installation-id`、`private-key.pem`、認証用Secretに `agents.json` が必要です。

## 3. ローカル環境でエージェントを起動する

```sh
export GITFORM_CONTROLLER_URL=https://gitform.example.net

gitform agent start
gitform agent status
gitform register ./repo-a ../repo-b
```

`GITFORM_CONTROLLER_URL` は実際のHTTPS URLに変更します。同一ホストでは `http://127.0.0.1:8444` を使えます。エージェントは手順1で作成した秘密キーを既定のパスから読みます。

`gitform register ./repo-a ../repo-b` は、エージェントが監視するローカルのGit作業ツリーを指定します。エージェントはこのディレクトリの変更や `.gitform/` の宣言を読み取るため、パスを指定すればどのディレクトリからでも登録できます。絶対パスと相対パスを指定でき、引数を省略すると現在のリポジトリを登録します。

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
