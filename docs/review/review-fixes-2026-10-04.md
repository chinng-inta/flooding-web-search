# レビュー修正記録（2026-10-04）

対象は[review-2026-10-04.md](review-2026-10-04.md)。原レビューを保持し、この文書へ対応内容を記録する。設計変更はADR-0001とAGENT.mdへ反映した。commit/pushは行っていない。

## 優先度A

| 指摘 | 対応 |
|---|---|
| A1 認証の再生・リレー | protocol 1.0。署名challenge、独立したclient nonce、方向・署名者・audience・role・TLS exporterを署名対象にする。pin付きack再生、別TLS接続へのchallenge移植、署名対象改ざんを回帰試験で拒否 |
| A2 query期限が共有WSを破壊 | 有界writerキューと接続専用5秒write期限へ分離。受理後のquery取消しではソケットを触らない。受信残り50msを要求。event配送は非ブロッキング。queue満杯・取消し・heartbeatを実WS単体試験、deadline後の同接続検索を実E2Eで検証 |
| A3 空白区切り日本語が0件 | Kagomeの空白・記号トークンを除外。空白なしの「分散型検索エンジン」へ「分散 検索」「分散、検索」が当たる実Bleveテスト |

## 優先度B

| 指摘 | 対応 |
|---|---|
| B1 partial常時true | partial=!complete。範囲制限はcoverage="bounded"。正常完了と期限切れを別にテスト |
| B2 公開要求元のホップ | 公開起点もhopsを1消費し、via_hopsへ1加算、転送上限を適用。公開起点0、直列の1ホップを検証 |
| B3 固定の選択順 | SHA-256(query_id, peer_id)で順序を変える。受信public宣言は許可した鍵に限定。設定した接続先は信頼する |
| B4 下流rank/from/総量 | 選択した子だけから結果を受ける。NAT内from/ホップを接続情報と照合。出所ごとのrank重複/top_kを制限。query全体の件数・受信bytes・hit数・出所数に独立予算を設け、不正/重複/未知JSONフィールドも計上。done出所も接続鍵と照合 |
| B5 URL表示 | Bleve stored URLとRRFの表示URLを保ち、正規化はキーへ限定。統合後もutm/fragment付き元URLが返ることを実E2Eで確認 |
| B6 URL検証の不一致 | 葉パッケージurlnormへ共通化。invalid percentは行番号/URL付きで投入前に拒否。semicolonは値の一部として保持 |
| B7 接続/再接続負荷 | handshakeも含む総接続128/IP16、鍵ごと1。rateをpeer_idに結び、切断後もTTL保持。外部要求を28枠に制限し、ローカル4枠を予約 |
| B8 半開接続 | Ping20秒/期限10秒。無応答peer検出の実WSテスト |
| B9 バージョン | 未知の同majorを一律受理せず、対応済み1.0だけ許可。1008/protocol_versionを返し、永久的なpolicy拒否は再試行を終了。判断はADRへ記録 |
| B10 peer_id別表現 | Strict base64と再エンコード一致。newline/欠損padding等を拒否し、設定pin・resultにも適用 |
| B11 API | loopback literal Host、同Origin、Fetch-Siteを検査。入力400/容量429/停止503を区別し、回帰テスト |

## 優先度C

| 指摘 | 対応 |
|---|---|
| C1 索引の不要posting | 新規マッピングの_all、text docvalues、url索引を無効化。既存索引の自動破壊はしない |
| C2 スコア | フィルタboost=0。jaとstandardの文書対象を分離し、ASCII二重加点を防ぐ。フィルタ前後のスコア一致を検証 |
| C3 lock/投入順序 | bbolt待ち1秒。CLI/daemonともJSONLを鍵・索引作成より先に検証。2重openの有限終了、入力不正時に鍵/索引を作らないことを検証 |
| C4 metrics | E2Eでsent、timeouts、duplicates、duration countの実値を確認。成功checkはassert完了後に追加 |
| C5 E2E不足 | CLI keygen/ingest、新規volume、決定的via_hops=1、同URL統合、英語/未分類、実WS三角とログ上の索引検索1回を追加。UUID付きの今回作成したvolumeだけを削除 |
| C6 単体試験不足 | 1ホップ直列、private多重接続の非転送、上限3/20、短い受信期限、rate再接続、TTL、親取消し、不正結果/総量、event詰まり、ローカル予約枠を追加。deadlineの実時間ガードを1秒へ緩めてrace時の変動に対応 |
| C7 CLI既定値 | flag.Visitで明示指定だけをAPIへ送る。daemonの設定値を優先 |
| C8 正規化 | 前後空白、非予約percent、hex大文字化、dot-segment、IDNA、flag/flag=を対応。encoded slashと同一キーの値順を保持。共通正規化器の冪等性を検証 |
| C9 レコード | exact enum、lang簡易形式、有限数、canonical peer_id、Normalizeで既定補完、指定peer_id保持、BOM、長行の行番号を対応 |
| C10 期限とstats | context causeでfailed/cancelled/timed_out/rejectedを区別。中継の早期終了を導入。期限時のstatsは受信済み範囲であり、全経路の完全集計は保証しない |
| C11 RRF | rank/peer_id順に浮動小数加算。表示レコードもrank/peer_id/経路順で選ぶ。到着順を変更するテスト |
| C12 wire肥大 | omitzeroで無関係なゼロ構造体/期限を省略。dupのJSONをテスト |
| C13 その他 | URL userinfo拒否、安定30秒までbackoffをリセットしない、不正結果1件で枝を閉じない、query_id期限をheap管理、定数集約、public_url/非有限rate検証、拒否/切断ログと理由を追加 |

## 採用を見送った追加提案と制限

- 未知minorの無条件受理は採用せず、互換性がテスト済みの版を将来追加する。
- Kagomeの助詞除外・原形化・NFKCやmutex除去は今回の空白/記号不具合と分ける。検索語の意味や並行安全性の検証なしに変更しない。
- allow_insecure_wsはlisten/dial共通の開発フラグを維持する。実運用ではfalse。任意鍵参加を許すallow_unlisted_relaysはこの開発設定でのみ使える。
- TLS終端プロキシ、結果署名、Sybil耐性、公開大規模運用は対象外。公開リレーの中継出所は信頼した相手の申告である。
- 既存索引の旧posting/キーは保持する。新正規化と最適化を必要とする場合は元JSONLを別index_pathへ再投入する。
- GitHub CIは設定のみ。この作業では手動commit/push前なので実行していない。
