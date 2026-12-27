# 次の改善点（2026-10-04、レビュー 4 ラウンド完了時点）

> 当時の提案の記録。§1のモジュールパス、LICENSE、SECURITY.md、CHANGELOG、配布の仕組みは2026-12-28に、§2の停止・死活・版の表示と鍵のバックアップの説明は2026-12-27〜28に対応した。

レビュー 4 の残項目（scheme/host 比較、送信側レートの設定鍵対応、索引パス v3、`.gitignore`）が反映されていることは確認した。ここからは「バグを探す」のではなく「次に投資すべきこと」を書く。欠陥の指摘ではなく、優先順位付きの提案。

## 0. まず止めるべきこと

**机上レビューの往復はここで止める。** 4 ラウンドで指摘の質は「設計の穴」→「可用性の崖」→「トレードオフの帰結が未記載」→「小修正」と収束した。一方で CI は 4 ラウンドとも未実行で、race・E2E の結果はすべてローカルの自己申告のまま。次の 1 手は commit/push → GitHub CI → VPS 2 台＋ローカルの実機で、机上では決められない値（リンク 5 q/s、経路キュー 64、認証待ち 32、レート表 4096、deadline 3s）を実測で確定すること。実機で出た問題だけをレビュー対象にする。

## 1. 公開前に必要な「製品としての体裁」

コードの質に比べてリポジトリの体裁が追いついていない。GitHub 公開を視野に入れているなら、次は小さいが必須。

- **モジュールパスが `example.com/flooding-web-search` のまま。** 公開前に本番パスへ置換する（全 import の一括置換と go.sum 再生成）。
- **LICENSE / SECURITY.md / CONTRIBUTING.md が無い。** SECURITY.md には、脅威モデルの要点（trusted_proxy は TLS 終端基盤を信頼する、同一ホスト内の canonical 申告は保証外、Sybil 耐性は MVP 外）と報告窓口を書く。ADR に散らばっている「受容したリスク」をここに集約すると読み手が助かる。
- **リリース手順が無い。** goreleaser で linux/amd64・arm64 のバイナリと multi-arch Docker イメージを出す。VPS が arm64 のこともある。
- **CHANGELOG.** review-fixes の 4 ファイルは実質そのまま CHANGELOG の原稿なので、Keep a Changelog 形式に起こす。
- **`.tmp/review3-before` `.tmp/review4-before` のようなソース丸ごとコピーが残っている。** git 管理に乗せたら不要。CI や `go vet ./...` の対象から外れていることだけ確認。

## 2. 運用性（実機に出すと最初に困るところ）

- **graceful shutdown / drain。** SIGTERM 時に、進行中クエリへ `done` を返し、配下ピアへ close 1001（going away）を送ってから終了する。今は接続が突然切れて相手側が `errParentDisconnected` で処理する。VPS の再デプロイが毎回「障害」に見えるのを避ける。
- **`/healthz` と `/readyz`。** プロキシ（nginx / Cloudflare）の upstream 監視と compose の healthcheck 用。readyz は「索引が開けて、設定済みリレーの少なくとも 1 本が接続済み」を返す。
- **`/v1/status` にビルド情報。** version / commit / build date / protocol_version / index_schema を載せる。複数ノードを運用し始めると「どのノードがどの版か」が最初の質問になる。
- **ログレベルの実行時変更。** `debug` は検索語を出すので、起動時固定ではなく SIGHUP か API で切り替えたい。
- **設定の検証コマンド `fwsd check -c config.yaml`。** 今は起動して初めて検証エラーが出る。デプロイ前に確認できると楽。
- **鍵のバックアップと紛失時の手順を文書化。** peer_id = 鍵なので、鍵を失うと別ピアになる。rotation は無いことも明記。

## 3. 可観測性（実機で「何が起きたか」を追えるように）

- **クエリ単位のトレース。** query_id はログに付いているが、ノードをまたいで追う手段が無い。最低限、要求元の API 応答に `trace` 配列（どのピアへ何 ms で送り、いつ done/dup が返ったか）を debug オプションで返す。OpenTelemetry を入れるのはまだ早いが、将来入れやすいよう `context` に trace を載せる形にしておく。
- **メトリクスのラベル。** `fws_query_sent_total` 等に `peer_id` ラベル（上限付き）と `reason`（rejected / failed / timed_out / dup）を付ける。「どのリンクが詰まっているか」が見えないと 5 q/s の天井を実測できない。
- **接続状態の一覧 API。** `/v1/peers` で接続中ピア・方向・role・認証モード・接続時刻・直近のレート拒否数を返す。E2E が内部で欲しがっているものでもある。

## 4. テストの質（量は十分、方向を変える）

テストは 4,100 行で量は足りている。足りないのは種類。

- **fuzz テスト。** `protocol` のデコード、`urlnorm.Normalize`、`record.Validate`、`identity.VerifyHandshake` は信頼できない入力を受ける境界なので、Go 標準の `testing.F` でコーパスを持つ。これまでのレビューで見つかった入力（`?q=100%`、`r3---sn`、`a..b`、複数行ヘッダ）をシードにする。panic 系（`merge.go` の nil deref 候補のような）はここで拾える。
- **property テスト。** `Normalize(Normalize(x)) == Normalize(x)` を全テストケースではなくランダム入力で。
- **ベンチマーク。** `RRF`、`Store.Search`、`filterResult` の `go test -bench`。資源制御のコードが増えた分、1 クエリあたりの CPU とアロケーションが気になる。
- **E2E の chaos。** 今の E2E は決められた順序で pause/stop する。ランダムに 1 ノードを kill / pause / 遅延させながら検索を回し、「partial になるが complete=false で返り、ノードは落ちない」を確認するスクリプトを 1 本。実機負荷の前段。
- **テストファイル名。** `review2_test.go`、`review3_test.go` はレビュー履歴としては分かるが、1 年後に読む人には何のテストか分からない。`budget_test.go`、`handshake_test.go` のように対象で命名し直す。

## 5. コード構造（次に手を入れる前に）

- **`node.go` 731 行 + `resources.go` 322 行。** ルーティング（child 選択・転送・押し下げ）、予算（allocateBudgets・filterResult）、レート（consumeRate・outbound）、ジョブ生存管理（deliver・nextEvent・run）に分ける。4 ラウンドの修正で責務が混ざっている。
- **`protocol` が `index.Hit` / `index.Filters` をワイヤ型に直接使っている。** ワイヤ型は `protocol` 内で閉じ、`index` との変換を 1 か所に置く。索引側の構造を変えるとプロトコルが変わる、という結合は将来の Jev 分類フィールド追加で効いてくる。
- **`Transport` インターフェースがどこからも参照されていない**（初回レビューから）。使うか消すか。iroh-go への差し替えを本気で残すなら、`node` が `Transport` 経由で `Dial/Listen` するよう戻す。
- **定数の層。** `defaults.go` の「設定で上書き可」と「固定の内部値」は ADR で区別されたが、コード上は同じファイルに並んでいる。別ファイル（`internal/config/internal.go`）に分けると意図が読める。

## 6. プロトコルの次（フェーズ 2 の前に入れておくと後が楽）

- **hello での capability 広告。** 今は「相手が小さい運用上限を使う場合は設定を揃える必要」（ADR-0003）。hello に `limits: {query_rate, burst, max_hops, max_result_bytes}` を載せ、送信側は相手の広告値と自分の値の小さい方を使う。設定を揃える運用負荷が消え、将来 minor を上げるときの互換性検証にも使える。
- **version negotiation。** 2.0 完全一致は ADR で決めた方針だが、hello に `supported_versions: ["2.0"]` を載せておけば、3.0 を出すときに「両方話せるピア」を経由して段階移行できる。今入れるのは配列 1 つだけ。
- **カテゴリプロファイルのスロット。** フェーズ 2 の変種 D（索引概要による転送）のために、hello または定期メッセージで `profile: {taxonomy_version, categories: {path: count}}` を送れる型だけ先に定義しておく。中身は空でよい。
- **結果の出所署名。** Sybil 耐性は MVP 外だが、「hit に出所ピアの署名を付ける」だけなら安い。中継ピアが出所を偽れなくなるので、trusted_proxy で受容した「中継出所は申告」の範囲が狭まる。

## 7. 索引とデータ

- **増分投入。** `fws ingest` は停止中の一括投入のみ。ローカル API に `POST /v1/records`（ループバック限定）を足せば、外部のツールからの継続的な流し込みや、将来のクローラが使える。
- **索引の統計。** `Store.Stats` は実装されているが未使用。`/v1/status` に文書数・索引サイズ・最終更新を出す。実機で「索引がどれだけ育ったか」が見えないと運用の判断ができない。
- **マイグレーションツール。** 「別パスへ再投入」は正しいが、元 JSONL を持っていない利用者は困る。旧索引の stored fields から JSONL を書き出す `fws export` があれば、再投入の前段になる。

## 8. 文書

- **AGENT.md が 447 行。** エージェント向け指示書と規範的な仕様が混ざり、「正典」規則のせいで修正のたびに差分が全行に及んだ（CRLF→LF も含む）。AGENT.md は「作業規約・スコープ・参照先」に絞って 150 行程度にし、規範的な仕様は `docs/spec/`（protocol.md、record.md、limits.md）へ移す。正典はそちら。
- **ADR は 4 本で良い形になっている。** 続ける。ただし ADR-0002〜0004 は「レビュー N への対応」が題名になっていて、後から探しにくい。題名は決定内容で付け直す（例: 0002 "TLS 終端プロキシを trusted_proxy モードで許可する"）。
- **利用者向けの「はじめに」が無い。** README は開発者向け。「VPS 1 台とローカル 1 台で動かす」10 分チュートリアルがあると、公開後の最初の利用者が詰まらない。

## 優先順位（私見）

1. §0（CI と実機）。これ無しで他をやっても机上の積み上げ。
2. §1 のモジュールパス・LICENSE・SECURITY.md（公開の前提）。
3. §2 の drain・healthz・ビルド情報（実機運用で即必要）。
4. §4 の fuzz（安く、信頼境界の panic を潰せる）。
5. §6 の capability 広告（フェーズ 2 の前に入れると設計が楽）。
6. §5・§8 のリファクタと文書再編（落ち着いたときに）。
