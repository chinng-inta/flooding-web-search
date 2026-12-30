# AIエージェントから使う

稼働中の自分のピアを、AIエージェントの検索手段にする。[MCP](https://modelcontextprotocol.io/)に対応したエージェントは`fws mcp`を、それ以外のプログラムはローカルのHTTP APIを使う。先に[はじめに](getting-started.md)の手順でピアを動かしておく。

## 使う前に

**エージェントが作った検索語は、見知らぬ参加者のピアに平文で届く。** エージェントは、会話や手元のファイルの内容を検索語に入れることがある。

- 個人情報や社内の情報を扱う作業では、この検索を使わせない。
- 検索の前に確認を求める設定にできるエージェントでは、確認を有効にする。
- 検索結果の題名と説明は、参加者が自由に書ける。エージェントをだます指示が書かれていることもある。検索結果を読んだエージェントに、確認なしで危険な操作をさせない。

検索語に入れない情報と、結果に従わないことは、ツールの説明にも書いてある。ただし、エージェントが必ず守るとは限らない。詳しくは[検索語と公開される情報](privacy.md)を参照。

## MCP

`fws mcp`は、標準入出力で通信するMCPサーバー。エージェントが必要なときに起動し、稼働中のfwsdへ検索を頼む。`fws mcp`はポートを開かず、索引、鍵、管理用の合言葉には触れない。

実行ファイルを使う場合の設定例。`command`は`fws`の絶対パスにする。

```json
{
  "mcpServers": {
    "fws": {"command": "/opt/fws/fws", "args": ["mcp"]}
  }
}
```

Dockerを使う場合は、ピアのコンテナの中で動かす。`-f`は、使っている`compose.yaml`の絶対パスにする。`-T`を忘れると通信できない。

```json
{
  "mcpServers": {
    "fws": {
      "command": "docker",
      "args": ["compose", "-f", "/opt/flooding-web-search/deploy/quickstart/compose.yaml", "exec", "-T", "fws", "fws", "mcp"]
    }
  }
}
```

設定を置く場所と書式は、エージェントによって違う。`api_listen`を変えた場合は、`mcp`の後に`-api http://127.0.0.1:18080`のように付ける。

### 別のPCのピアを使う（HTTP）

1台のピアを、複数のPCのエージェントから使える。エージェントのPCに、`fws`もピアも要らない。ピアの設定に次を加えて再起動する。

```yaml
mcp:
  listen: 0.0.0.0:8090
```

合言葉が、`key_path`と同じディレクトリの`mcp.token`に作られる。合言葉を知る人は、このピアを通して検索できる。変えるには、ファイルを消して再起動する。Dockerでは、`compose.yaml`でポート8090も公開する。

**通信は暗号化されない。** 検索語と合言葉は、同じネットワークから読み取られうる。家庭内などの信頼できるLANだけで使い、ルーターでポートを開けない。外から使う場合は、`listen`を`127.0.0.1:8090`などにし、HTTPSを終端するプロキシを前に置く。

HTTPのMCPに直接つなげるエージェントには、URL`http://ピアのIP:8090/mcp`と、ヘッダー`Authorization: Bearer 合言葉`を設定する。

Claudeのデスクトップアプリの「カスタムコネクタ」は、[Anthropicのサーバーから接続する](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp)ため、LANのピアには届かない。代わりに、Node.js 18以上を入れたPCで[mcp-remote](https://github.com/geelen/mcp-remote)を使う。アプリの起動中は、小さな中継のプロセスが動く。

```json
{
  "mcpServers": {
    "fws": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "http://192.0.2.10:8090/mcp", "--transport", "http-only", "--allow-http", "--header", "Authorization:${AUTH_HEADER}"],
      "env": {"AUTH_HEADER": "Bearer 合言葉"}
    }
  }
}
```

### ツール

| ツール | 内容 |
|---|---|
| `search` | 検索する。`query`は必須。`lang`、`categories`、`top_k`（既定10、最大50）で絞る |
| `list_categories` | [分類の一覧](categories.md)を返す。通信はしない |

`search`は、URL、題名、説明（500文字まで）、言語、分類、結果を返したピアの鍵、信頼するピアの結果かどうかを返す。**本文は返さない。** 必要なら、エージェントがURLを別の手段で開く。

索引への投入と削除は、MCPからはできない。

## HTTP API

`api_listen`（既定は`127.0.0.1:8080`）で待ち受ける。同じホストのループバックIPからだけ使える。Dockerの例では、コンテナの中からだけ使える。

| 窓口 | 内容 |
|---|---|
| `GET /v1/search` | 検索する。`q`は必須。`top_k`、`lang`、`category`、`hops_remaining`、`timeout`を指定できる |
| `GET /v1/categories` | 分類の一覧 |
| `GET /v1/status` | 自分のピアの状態。`connections`が0なら、自分の索引だけを検索する |
| `GET /v1/openapi.json` | 上の3つの定義（OpenAPI 3.1） |

```sh
curl -G 'http://127.0.0.1:8080/v1/search' --data-urlencode 'q=分散 検索' -d lang=ja -d category=/Technology -d top_k=5
```

検索に失敗すると、`error`に説明、`code`に種別を入れて返す。

| HTTP | `code` | 対応 |
|---|---|---|
| 400 | `invalid_request` | 条件を直す |
| 429 | `busy` | 数秒待ってやり直す |
| 503 | `shutting_down` | ピアを起動し直す |

## 結果の読み方

- 検索の対象は、URL、題名、説明、分類。文章で尋ねるより、題名に出てきそうな語を並べる。
- `partial=true`は、一部のピアの結果が欠けていることを示す。短い時間に続けて検索した場合にも出る。
- 0件でも、そのページがないことを意味しない。検索できるのは、つながっているピアの一部だけ。
