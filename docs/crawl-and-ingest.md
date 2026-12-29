# Webクローラーで集めて投入する

自分のサイトなどのページから題名とURLを集め、自分のピアの索引に入れるまでの例。fwsd自体はクロールしない。JSONLを作れれば、どのクローラーでも使える。

例の[crawl.py](../examples/crawler/crawl.py)は、1つのサイトだけを1ページずつ巡回する小さなスクリプト。Python 3.10以上で動き、追加のパッケージは要らない。

## 始める前に

- **自分が管理するサイトか、クロールを認めているサイトを対象にする。** robots.txtで許可されていても、利用規約で自動取得を断っているサイトは対象にしない。
- 提供するピア（`serve: true`）に入れたデータは、誰の検索にも出る。社内のページや、URLを知る人だけに見せているページを入れない。[配る内容と削除の基準](content-policy.md)も読む。
- 説明文は、転載してよいものだけを入れる。迷う場合は`--no-description`を付け、題名とURLだけにする。

## 1. 集める

リポジトリのルートで実行する。URLと、`--agent`の名前と連絡先は、自分のものに置き換える。相手のサイトの運営者が、アクセスの主を確かめて連絡できるようにするため。

```sh
python examples/crawler/crawl.py https://www.example.com/ --agent "my-crawler/1.0 (+https://www.example.net/bot)" --limit 50 --out records.jsonl
```

`records.jsonl`に、1行に1ページの情報を書く。

```json
{"url":"https://www.example.com/post","title":"記事の題名","description":"ページの説明","fetched_at":"2026-01-01T00:00:00Z","lang":"ja"}
```

| 指定 | 内容 |
|---|---|
| `--limit` | 取得するページ数の上限。既定は50 |
| `--delay` | 取得の間隔の秒数。既定は5、最小は1。robots.txtの`Crawl-delay`のほうが長ければ、そちらに従う |
| `--category` | 全件に付ける[分類](categories.md)。例：`--category /Technology/AI`。複数指定できる |
| `--no-description` | 説明文を入れない |

### 例が守ること

- robots.txtを最初に読み、拒否されたページは取得しない。robots.txtがサーバーの障害などで読めなければ、何も取得せずに止まる。
- `noindex`のページは書き出さず、`nofollow`のリンクはたどらない。
- 最初のURLと同じスキームとホストのページだけをたどる。転送先も同じように確かめる。
- 相手が429か503を返したら、そこで止まる。書き出した分は残る。
- 本文は保存しない。書き出すのは、URL、題名、`meta description`、言語、取得した時刻だけ。

JavaScriptで表示するページ、サイトマップ、前回からの差分の取得には対応していない。必要なら、[Scrapy](https://docs.scrapy.org/)などのクローラーを使い、同じ形式のJSONLを書き出す。

## 2. 中身を確かめる

投入の前に`records.jsonl`を開き、配ってよいものだけかを確かめる。不要な行は削除する。

使える項目は次のとおり。`url`と`title`は必須で、ほかは省ける。

| 項目 | 内容 |
|---|---|
| `url`、`title` | ページのURLと題名 |
| `canonical_url` | 正規のURL。同じページの重複をまとめるのに使う |
| `description` | 説明文 |
| `lang` | `ja`、`en-US`などの言語 |
| `content_type` | `article`、`docs`、`forum`、`product`、`listing`、`other`のいずれか |
| `categories` | `[{"path":"/Technology/AI","p":1}]`の形式の[分類](categories.md) |
| `fetched_at` | 取得した時刻 |

## 3. 投入する

[はじめに](getting-started.md)の手順で動かしているピアに、止めずに投入する。`deploy/quickstart`で実行する。WindowsのGit Bashでは、先に`export MSYS_NO_PATHCONV=1`を実行する（[理由](getting-started.md#dockerを使う場合)）。

```sh
docker compose cp ../../records.jsonl fws:/data/records.jsonl
docker compose exec -T fws fws ingest -live -config /etc/fws/config.yaml -file /data/records.jsonl
```

Dockerを使わない場合は、次のようにする。

```sh
fws ingest -live -config config.yaml -file records.jsonl
```

- 1行でも形式の誤りがあれば、何も変更しない。
- 応答の`records`は入れた件数、`documents`は索引全体の件数。
- 同じURLをもう一度投入すると、新しい内容に置き換わる。件数は増えない。
- 1回の上限は32MiB。それより大きければ分ける。

## 4. 検索して確かめる

```sh
docker compose exec -T fws fws search -q 題名に含まれる語 -hops 0
```

`-hops 0`は、自分の索引と、つないだ公開ピアまでの検索。他の参加者の検索対象にするには、設定の`serve`を`true`にする（[はじめに](getting-started.md#4-自分のデータを提供する)）。

## 定期的に更新する

1と3を、cronやWindowsのタスクスケジューラで順に実行する。相手のサイトの更新の頻度に合わせ、多くても1日1回程度にする。

- 1が失敗したら、3を実行しない。crawl.pyは、途中で止まると終了コード1を返す。
- 消えたページは、索引から自動では消えない。`fws delete -live`で消す（[運用](operations.md#稼働中の索引の更新)）。
- 索引から消したものを再び入れないようにするには、[除外リスト](exclusion-list.md)に載せる。
