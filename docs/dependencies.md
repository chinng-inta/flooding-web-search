# 依存選択とビルド

AGENT.mdの指定に従い、Bleve v2.5.3、coder/websocket v1.8.14、ULID v2.1.1、Prometheus client v1.23.2、yaml.v3 v3.0.1を固定。署名・ログ・HTTPは標準ライブラリを使う。

日本語検索は[公式Kagome](https://github.com/ikawaha/kagome) v2.11.0とIPA辞書v1.2.6を追加。AGENT.mdにあったBleve `analysis/lang/ja` は選択したBleve版に存在しないので、KagomeのtokenizerをBleveへ登録する。CJK bigramは形態素解析を行わず、外部MeCabはcgo/外部インストールを増やすため採用しない。Kagomeはpure Go。辞書は配布物に入れず、最初の起動時に取得する（[ADR-0012](adr/0012-download-dictionary.md)）。Kagomeの最小Go版は1.24だが、このプロジェクトはDocker/CIともGo 1.25を使用する。

BM25は[公式Bleveのテスト](https://github.com/blevesearch/bleve/blob/v2.5.3/index_test.go)と依存ソースの`IndexMapping.ScoringModel`を確認して設定。[coder/websocketの仕様](https://pkg.go.dev/github.com/coder/websocket)に従いReadLimitとcontext deadlineを強制する。

BleveのmoduleにはFaiss等が推移依存として現れるが、vectorsビルドタグを有効にせず、`CGO_ENABLED=0`でdaemonとCLIをビルドする。race detectorの検査時だけGoの要件でCGO_ENABLED=1を使用する。MVPの出荷バイナリにはcgoを使わない。

MCPサーバー（`fws mcp`）には[公式のGo SDK](https://github.com/modelcontextprotocol/go-sdk) v1.9.1と、引数の制約を書くための`google/jsonschema-go`を使う。仕様の版ごとの違いを自作で追わないため（[ADR-0014](adr/0014-agent-interface.md)）。Skills over MCPは、SDKの対応した版が公開されるまで、独自メソッドとして加えている（[ADR-0018](adr/0018-agent-skill.md)）。

クローラー（`fws crawl`）のHTMLの解析と文字コードの変換には、`golang.org/x/net`のhtmlとhtml/charsetを使う。Web全体の巡回の記録には、索引のblevesearchも使っている`go.etcd.io/bbolt`を使う。分類サービスの各社のSDKは使わず、標準ライブラリで呼ぶ（[ADR-0015](adr/0015-crawler-and-classifiers.md)）。

ユーザーの指示に従い、commit/pushは手動作業として残す。

URLの国際化ドメイン正規化には新たに追加した`golang.org/x/net` v0.43.0のidnaを使用する。`golang.org/x/text`も関連依存として新規追加した。手書きPunycodeの誤りを避ける。pure Goを維持する。`make build`は全パッケージをビルドし、実際のcmd依存グラフにgo-faissが含まれないことも検査する。
