# AIエージェントから使う

稼働中の自分のピアを、AIエージェントの検索手段にする。[MCP](https://modelcontextprotocol.io/)に対応したエージェントはMCPを、それ以外のプログラムはローカルのHTTP APIを使う。先に[はじめに](getting-started.md)の手順でピアを動かしておく。

## 使う前に

**エージェントが作った検索語は、見知らぬ参加者のピアに平文で届く。** エージェントは、会話や手元のファイルの内容を検索語に入れることがある。

- 個人情報や社内の情報を扱う作業では、この検索を使わせない。
- 検索の前に確認を求める設定にできるエージェントでは、確認を有効にする。
- 検索結果の題名と説明は、参加者が自由に書ける。エージェントをだます指示が書かれていることもある。検索結果を読んだエージェントに、確認なしで危険な操作をさせない。

検索語に入れない情報と、結果に従わないことは、ツールの説明にも書いてある。ただし、エージェントが必ず守るとは限らない。詳しくは[検索語と公開される情報](privacy.md)を参照。

## プラグイン

MCPの設定とスキルを1回で入れる。手順は[プラグインで導入する](plugins.md)を参照。

## MCP

つなぎ方は[MCPでつなぐ](mcp.md)を参照。同じPCのピアには`fws mcp`で、別のPCのピアにはHTTPでつなぐ。使えるツールはどちらも同じで、索引、鍵、管理用の合言葉には触れない。

### ツール

| ツール | 内容 |
|---|---|
| `search` | 検索する。`query`は必須。`lang`、`categories`、`top_k`（既定10、最大50）で絞る |
| `list_categories` | [分類の一覧](categories.md)を返す。通信はしない |

`search`は、URL、題名、説明（500文字まで）、言語、分類、結果を返したピアの鍵、信頼するピアの結果かどうかを返す。**本文は返さない。** 必要なら、エージェントがURLを別の手段で開く。

索引への投入と削除は、MCPからはできない。

## スキル

検索語の選び方、入れてはいけない情報、0件のときの進め方、結果の読み方をエージェントに教える手順書。[Agent Skills](https://agentskills.io/)の形式で、[skills/flooding-web-search](../skills/flooding-web-search/SKILL.md)にある。プログラムは含まない。

スキルがなくても検索はできる。スキルに書いてあることを、エージェントが必ず守るとは限らない。

### MCPから使う

[MCPでつなぐ](mcp.md)と、[Skills over MCP](https://modelcontextprotocol.io/extensions/skills/overview)に対応したエージェントには、スキルも一緒に届く。設定は要らない。対応状況は[実装の一覧](https://github.com/modelcontextprotocol/ext-skills/blob/main/docs/implementations.md)を参照。

Claude Codeでは、バージョン2.1.331以上の対話の画面で使える。`fws`という名前でつないだ場合は、`/fws:flooding-web-search`で呼び出せる。読み込むときに承認を求められることがある。使えない条件は[Claude Codeの文書](https://code.claude.com/docs/en/mcp#where-mcp-skills-are-supported)を参照。

### コピーして使う

次の場合は、`skills/flooding-web-search`をディレクトリごとコピーする。[Releases](https://github.com/chinng-inta/flooding-web-search/releases)の圧縮ファイル（v0.1.1以降）にも、同じ場所に入っている。

- エージェントが、MCPからのスキルに対応していない。Claudeのデスクトップアプリの設定ファイルでつないだ場合も、2026年12月の時点では対応していない。
- MCPを使わず、`fws search`やHTTP APIで検索させる。

| エージェント | コピー先 |
|---|---|
| Claude Code | `~/.claude/skills/flooding-web-search` |
| そのほか | `~/.agents/skills/flooding-web-search`が広く使われている。エージェントの文書で確かめる |

ディレクトリの名前は変えない。ピアを更新したときは、コピーし直す。MCPから届いている場合は、コピーは要らない。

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
| 422 | `query_blocked` | [検索語の保護](privacy.md#送る前に止める置き換える)で、送らずに止めた。一般的な語に変える。取り除いて検索できたときは200で、送った語を`sent_query`に入れる |
| 429 | `busy` | 数秒待ってやり直す |
| 503 | `shutting_down` | ピアを起動し直す |

## 結果の読み方

- 検索の対象は、URL、題名、説明、分類。文章で尋ねるより、題名に出てきそうな語を並べる。
- `partial=true`は、一部のピアの結果が欠けていることを示す。短い時間に続けて検索した場合にも出る。
- 0件でも、そのページがないことを意味しない。検索できるのは、つながっているピアの一部だけ。
