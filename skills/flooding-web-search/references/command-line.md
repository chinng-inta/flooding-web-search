# コマンドとHTTP API

MCPの`search`ツールがないときの検索方法。ピアを動かしているPCで使う。どの方法でも、検索語は見知らぬ参加者のピアに届く。

## fwsコマンド

```sh
fws search -q '検索語' -top-k 10
fws search -q '検索語' -lang ja -category /Technology/AI
```

Dockerでピアを動かしている場合は、その`compose.yaml`のあるディレクトリで実行する。

```sh
docker compose exec -T fws fws search -q '検索語' -top-k 10
```

結果はJSONで返る。`hits`の各件の`url`、`title`、`description`を読む。

検索語は引用符で囲む。検索語に`'`が含まれる場合は取り除く。

## HTTP API

同じPCのループバックからだけ使える。Dockerの例の構成では、コンテナの外からは使えない。

```sh
curl -sG 'http://127.0.0.1:8080/v1/search' --data-urlencode 'q=検索語' -d top_k=10 -d lang=ja
```

| 窓口 | 内容 |
|---|---|
| `GET /v1/search` | 検索する。`q`は必須。`top_k`（1〜50）、`lang`、`category`で絞る |
| `GET /v1/categories` | 分類の一覧 |
| `GET /v1/status` | ピアの状態。`connections`が0なら、自分の索引だけを検索する |

エラーの`code`が`busy`なら、数秒待って1回やり直す。`invalid_request`なら、条件を直す。
