# flooding-web-search

中央の検索サーバーを持たない、参加型の分散Web検索です。参加者がそれぞれ自分の索引を持ち寄り、検索は参加者のピアをたどって結果を集めます。登録や承認は要りません。

**使い始めるには[はじめに](docs/getting-started.md)をご覧ください。** 検索語は見知らぬ参加者のピアにも届くため、先に[検索語と公開される情報](docs/privacy.md)を読んでください。

ライセンスは[AGPL-3.0](LICENSE)です。改造版を公開運用する場合の条件と、ソースコードの入手先は[ライセンス](docs/license.md)を参照してください。

問い合わせと削除の依頼は chinng-dev@agentmail.to で受け付けます。脆弱性は[セキュリティ](SECURITY.md)、削除の依頼は[配る内容と削除の基準](docs/content-policy.md)を先に読んでください。

## 仕組み

Go＋Bleve（BM25）＋WebSocketで動く、中央検索サーバーを持たない分散Web検索です。各ノードは独立した索引を持ちます。公開ピア間の限定フラッディングと、公開ピアからNAT内ピアへの双方向WebSocket問い合わせで結果を集め、要求元がRRFで統合します。

## 文書

| 目的 | 文書 |
|---|---|
| 初めて使う、鍵をバックアップする、自分のデータを提供する | [はじめに](docs/getting-started.md) |
| ダブルクリックで始める | [いちばん簡単な始め方](docs/getting-started.md#いちばん簡単な始め方) |
| ブラウザーの画面で検索し、接続先や設定を変える | [画面で使う](docs/web-ui.md) |
| 検索語が誰に見えるか、何が公開されるかを知る | [検索語と公開される情報](docs/privacy.md) |
| 配る内容と、削除の基準を知る | [配る内容と削除の基準](docs/content-policy.md) |
| 脆弱性を報告する | [セキュリティ](SECURITY.md) |
| 変更点を知る、新しい版を配る | [変更履歴](CHANGELOG.md)、[配布の手順](docs/release.md) |
| VPSに公開ピアを置く | [VPSに公開ピアを置く](docs/relay.md) |
| NorthflankなどのPaaSに公開ピアを置く | [Northflankに公開ピアを置く](docs/northflank.md) |
| Cloudflare Tunnelやnginxで公開する、公開ピア同士をつなぐ | [プロキシ公開の設定](docs/proxy.md) |
| 公開ピアの証明書を取得し、自動更新する | [公開ピアの証明書](docs/tls-certificates.md) |
| 死活の確認、警告、停止、稼働中の索引の更新、状態の一覧 | [運用](docs/operations.md) |
| 分類の一覧を見る | [カテゴリの一覧](docs/categories.md) |
| ClaudeなどにMCPでつなぐ | [MCPでつなぐ](docs/mcp.md) |
| AIエージェントのプラグインで簡単に導入する | [プラグインで導入する](docs/plugins.md) |
| AIエージェントでの注意、スキル、ツールとHTTP APIの内容を知る | [AIエージェントから使う](docs/agents.md) |
| Webクローラーで集めて索引に入れる | [Webクローラーで集めて投入する](docs/crawl-and-ingest.md) |
| 特定のページやサイトを除外する | [除外リストの運用手順](docs/exclusion-list.md) |
| 旧版の索引を更新する | [索引の版を更新する](docs/index-migration.md) |
| 仕組みを知る | [設計](docs/design.md)、[プロトコル](docs/protocol.md)、[依存の選択理由](docs/dependencies.md)、[設計の決定（ADR）](docs/adr/) |

## 5ノードを試す

Dockerだけで起動できます。以下はリポジトリのルートで実行します。

```powershell
docker compose -p fws-mvp -f deploy/compose/compose.yaml up -d --build
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws status
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws search -q network-check
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec b fws search -q network-check -hops 0
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws search -q 検索 -lang ja -category /Computers
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws metrics
docker compose -p fws-mvp -f deploy/compose/compose.yaml down
```

P・Qが公開ピア役、AはPとQへ、BはPへ、CはQへ接続します。起動直後は再接続バックオフ中の場合があるため、Aの`connections=2`、B/Cの`connections=1`を確認してください。5つの索引に各50件のテストデータを投入します。`network-check`は各索引に1件ずつ存在します。

検証環境はDockerの内部ネットワークだけに接続し、ホストへのポート公開はしません。開発用の`ws://`を明示的に許可しています。実環境ではWSSとTLS証明書を使い（[公的CAの証明書の取得と自動更新](docs/tls-certificates.md)）、`trusted_relays`または固定鍵付き`peers`に許可する公開リレーを設定してください。`allow_unlisted_relays`は隔離した開発WS専用です。

NAT内ピアは、既定では登録なしで公開ピアに参加できます（`admission.mode: open`）。許可した鍵だけに絞る設定と、再起動なしで鍵を拒否・許可する一覧ファイルもあります。詳細は[ADR-0007](docs/adr/0007-open-admission-and-newcomer-limits.md)を参照してください。

検索結果の順位では、信頼するピアを`ranking.trusted_peers`に指定できます。指定していないピアが同じURLを何台で返しても、加点は全員で1回分です。設定しなくても検索できます。詳細は[ADR-0009](docs/adr/0009-trust-aware-ranking.md)を参照してください。

通信仕様は3.0です。2.0以前とは接続できないため、全ピアを同時に更新してください。結果には出所ピアの署名が付き、中継ピアによる書き換えを検出します（[ADR-0008](docs/adr/0008-signed-result-manifest.md)）。直接TLSに加え、Cloudflare Tunnel/nginxでTLSを終端する公開ピアをサポートします。[プロキシ公開の設定](docs/proxy.md)を参照してください。プロキシを信頼する構成で、外部WSS・接続先鍵固定・保護された内部originが必須です。

既存索引は形式の版を検査し、無印・非対応なら再投入案内を出して起動を止めます。既存データは保持し、元JSONLから別のindex_pathへ再投入してください。現在の索引版はfws-index/3-urlnorm/3-kagome/2です。Compose利用者向けの[鍵と旧索引を保持する更新手順](docs/index-migration.md)を用意しています。

## ローカルで動かす

Go 1.25以上でビルドします。cgoは不要です。日本語の辞書は、最初の投入か起動のときにGitHubから取得します（[説明](docs/getting-started.md#日本語の辞書)）。

```sh
make build
cp config.example.yaml config.yaml
# config.yamlの接続先を編集する。単独試験ではpeersを空にする。
./bin/fws keygen -out data/identity.key
./bin/fws ingest -config config.yaml -file testdata/sample.jsonl
./bin/fwsd -config config.yaml
# 別の端末から
./bin/fws search -q 検索 -lang ja
```

言語フィルタはjaでja-JPも含みます。結果統合には同一ホストのcanonicalだけを採用し、別ホストの申告は表示URLへ戻します。同じ秘密鍵は1インスタンスだけで使ってください。

索引からの削除は`fws delete -config config.yaml -file records-to-delete.jsonl`で行います。fwsdの稼働中は、投入・削除のどちらにも`-live`を付けてください（[運用](docs/operations.md#稼働中の索引の更新)）。JSONLを先に全行検証し、破損行を無視して投入することはありません。APIは`127.0.0.1:8080`でのみ受け付けます。

```sh
curl 'http://127.0.0.1:8080/v1/search?q=search&hops_remaining=2&top_k=20'
curl 'http://127.0.0.1:8080/v1/status'
curl 'http://127.0.0.1:8080/metrics'
```

`partial=true`は、選択経路に期限切れ・失敗・取消し・拒否があったこと、または出所ピアの目録にある結果の一部が届かなかったこと（`missing_hits`）を示します。正常完了は`partial=false`です。`coverage="bounded"`は検索範囲が制限されていることを示します。`complete=true`なら今回選択した経路は期限内に完了しました。`complete=false`なら期限切れ・失敗・負荷制限のため経路の一部が完了していません。出所は各ヒットの`peer_id`・`via_hops`と`sources`に残します。

## 検証

```sh
make test lint licenses
make e2e
```

`make e2e`は、5ノードの検証に続けて、除外リストの検証`scripts/e2e_exclusion.py`も実行します。

Windowsでは`python scripts/e2e.py`で同じE2Eを実行できます。毎回新しいvolumeへCLIで投入し、5ノード統合、公開/非公開起点のホップ0、via_hops=1、URL統合、混在言語、serve=false、応答停止、共有接続の継続、再接続、実WS三角、メトリクスの値を検証します。終了後は今回作成したプロジェクトとvolumeだけを削除します。`FWS_E2E_KEEP=1`で終了後もノードを残せます。

設定の`crawl`はfalse固定で、クロールは別コマンドの`fws crawl`で行います。画面で設定すると、`fwsd`が`fws crawl`を別プロセスで動かします。カテゴリルーティング・動的ピア発見はフェーズ2です。検索対象はURL・タイトル・説明・分類メタデータで、本文全文は索引化も配布もしません。詳細は[設計](docs/design.md)、[プロトコル](docs/protocol.md)、[依存の選択理由](docs/dependencies.md)を参照してください。
