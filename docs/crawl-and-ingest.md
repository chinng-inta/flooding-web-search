# Webクローラーで集めて投入する

自分のサイトなどのページから題名とURLを集め、自分のピアの索引に入れるまでの手順。集めるのは`fws crawl`、入れるのは`fws ingest`。[画面](web-ui.md#クローラー)で設定すると、`fwsd`に集めさせ、確認して入れることもできる。設定しない限り、`fwsd`が自動でクロールすることはない。JSONLを作れれば、ほかのクローラーでも使える。

## 始める前に

- 巡回には、決めたサイトだけを集める`sites`と、リンクをたどってWeb全体へ広げる`web`がある。
- **`sites`では、自分が管理するサイトか、クロールを認めているサイトを対象にする。** 利用規約で自動取得を断っているサイトは対象にしない。`web`では1つずつ確かめられないので、取得を断るサイトの分かっているドメインを`exclude`に書く。
- 提供するピア（`serve: true`）に入れたデータは、誰の検索にも出る。社内のページや、URLを知る人だけに見せているページを入れない。[配る内容と削除の基準](content-policy.md)も読む。
- 説明文は、転載してよいサイトだけで`description: true`にする。省略すると、題名とURLだけを書き出す。

## 1. 集める

[見本](../examples/crawl.yaml)を`crawl.yaml`として保存し、`agent`とサイトを自分のものに書き換える。`agent`は、相手のサイトの運営者が、アクセスの主を確かめて連絡できるようにするためのもの。

```yaml
agent: "my-crawler/1.0 (+https://www.example.net/bot)"
sites:
  - start: https://www.example.com/
    limit: 200
    delay: 5s
    categories: [/Technology]
  - start: https://docs.example.com/
classifier:
  provider: none
```

| `sites`の項目 | 内容 |
|---|---|
| `start` | 最初のURL。同じホストは1回だけ書ける |
| `limit` | 取得するページ数の上限。既定は50 |
| `delay` | 取得の間隔。既定は`5s`、最小は`1s`。robots.txtの`Crawl-delay`のほうが長ければ、そちらに従う |
| `categories` | 全ページに付ける[分類](categories.md) |
| `description` | `true`にすると、`meta description`を1024バイトまで入れる。既定は`false` |

```sh
fws crawl -config crawl.yaml -out records.jsonl
```

`records.jsonl`に、1行に1ページの情報を書く。終わると、サイトごとの件数と、書き出さなかった理由を標準エラー出力に出す。

[はじめに](getting-started.md)のDockerの構成では、`deploy/quickstart`で次のようにする。WindowsのGit Bashでは、先に`export MSYS_NO_PATHCONV=1`を実行する（[理由](getting-started.md#dockerを使う場合)）。

```sh
docker compose cp crawl.yaml fws:/data/crawl.yaml
docker compose exec -T fws fws crawl -config /data/crawl.yaml -out /data/crawled.jsonl
docker compose cp fws:/data/crawled.jsonl ../../records.jsonl
```

最後の行で、結果をコンテナから取り出し、リポジトリのルートに`records.jsonl`として保存する。コンテナの中のファイル名は、3で投入するファイルと分ける。同じ名前にすると、次に集めるときに書き込めない。

### 守ること

- robots.txtを最初に読み、拒否されたページは取得しない。robots.txtがサーバーの障害などで読めなければ、そのサイトは取得しない。
- `noindex`のページは書き出さず、`nofollow`のリンクはたどらない。
- 最初のURLと同じスキームとホストのページだけを、1ページずつ取得する。転送先も同じように確かめる。
- 相手が429か503を返すか、取得に5回続けて失敗したら、そのサイトをやめて次のサイトへ進む。
- 家庭内や社内のアドレスには接続しない。自分の環境で試すときだけ、設定に`allow_private: true`を加える。
- 本文は保存しない。書き出すのは、URL、題名、言語、分類、取得した時刻と、許可した説明文だけ。

ページは、robots.txtに書かれたサイトマップ（なければ`/sitemap.xml`）と、ページ内のリンクから探す。JavaScriptで表示するページと、前回からの差分の取得には対応していない。

### Web全体へ広げる

`sites`の代わりに`web`を書くと、入口のページからリンクをたどり、サイトをまたいで広げる。1回の実行は上限で止まり、次の実行は続きから始まる。

```yaml
agent: "my-crawler/1.0 (+https://www.example.net/bot)"
web:
  state: /var/lib/fws/web.db
  seeds:
    - https://www.example.com/
  wikipedia: [ja, en]
  limit: 200
classifier:
  provider: jev
```

| `web`の項目 | 内容 |
|---|---|
| `state` | 巡回の記録を置くファイル。待っているURLと、見つけたURLを覚える |
| `seeds` | 入口のURL |
| `wikipedia` | 入口を得るWikipediaの言語版。実行のたびに、言語版ごとに無作為に選ばれた20記事の外部リンクを、公式のAPIで得て入口に加える。鍵や登録は要らない |
| `limit` | 1回の実行で取得するページ数。既定は200 |
| `per_host` | 1回の実行で、1つのドメインから取得するページ数。既定は5 |
| `max_host` | 通算で、1つのホストから取得するページ数。既定は200 |
| `workers` | 同時に回るホストの数。既定は4 |
| `delay` | 同じホストの取得の間隔。既定は`5s` |
| `exclude` | 取得しないドメイン。サブドメインも含む |

- まだ回っていないホストを先に、その中ではリンク元の多いホストを先に回る。
- `sites`と同じく、robots.txt、`noindex`、`nofollow`に従い、公開されていないアドレスには接続しない。
- **`classifier`が必須。** 見知らぬページを配ることになるため、分類と同時に、性的なページ、違法な販売、海賊版、詐欺、スパム、個人情報を晒すページかを判定し、当たれば書き出さない。メンテナンス中や閉鎖のお知らせ、エラー、ログイン、検索結果、利用規約など、検索結果として役に立たないページも除く。判定は間違うことがある。見つけた不適切なページは、[除外リスト](exclusion-list.md)に載せて消す。
- 説明文は書き出さない。
- 一度取り出したURLは、取得に失敗したものも含めて、もう取得しない。結果は`-out`のファイルに追記される。投入が済んだら、次の実行の前にファイルを消す。
- `wikipedia`で使うのは記事の外部リンクだけで、記事の文章は使わない。APIの[作法](https://www.mediawiki.org/wiki/API:Etiquette)に従い、`agent`に連絡先を入れ、問い合わせは1つずつ行う。

### 自動で分類する

`classifier`で、ページを[分類の一覧](categories.md)に振り分けるサービスを選べる。3つとも、決まった選択肢から選んで確率を返す専用のAPIを使う。

```yaml
classifier:
  provider: jev
```

| `provider` | サービス | 既定の`model` | APIキーの環境変数 |
|---|---|---|---|
| `none` | 使わない（既定） | | |
| `jev` | [TypeSafe AIのJev](https://docs.typesafe.ai/) | `jev-latest` | `TYPESAFE_API_KEY` |
| `openai` | [OpenAIのDecisions API](https://developers.openai.com/api/docs/guides/decisions) | `gpt-6-luna` | `OPENAI_API_KEY` |
| `gemini` | [GeminiのDecisions API](https://aistudio.google.com/docs/decisions-api) | `gemini-decision-2` | `GEMINI_API_KEY` |

- **ページのURL、題名、説明文、本文の冒頭（2000バイトまで）を、選んだサービスへ送る。** `description: false`でも、分類のためには送る。送った内容の扱いは、各社の規約で確かめる。Geminiの無料枠では、送った内容が製品の改善に使われる。
- 料金は各社の規約に従って利用者にかかる。1ページにつき1回呼ぶ。混雑などでやり直すと、最大3回になる。
- APIキーは設定に書かない。環境変数で渡すか、鍵だけを書いたファイルの場所を`api_key_file`に書く。
- 確率が`threshold`（既定`0.5`）以上の分類だけを付ける。細かい分類で決めきれなければ、上の階層の分類を付ける。`/News`は話題と別に判定する。どれにも当たらなければ、分類なしで書き出す。
- 分類に失敗したページは書き出さない。APIキーの誤りか、3ページ続けての失敗では、全体を止める。
- 使ったモデルと分類の一覧の版を、レコードの`classifier`に残す。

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
| `classifier` | 自動分類に使ったモデルと、分類の一覧の版 |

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

- 一部のサイトの失敗では、残りを書き出して終了コード0を返す。どのサイトからも書き出せないときと、分類サービスが使えないときは1を返す。1なら、3を実行しない。
- 消えたページは、索引から自動では消えない。`fws delete -live`で消す（[運用](operations.md#稼働中の索引の更新)）。
- 索引から消したものを再び入れないようにするには、[除外リスト](exclusion-list.md)に載せる。
