# AGENT.md — flooding-web-search

このファイルは、本リポジトリで作業するコーディングエージェント（および人間）向けの指示書です。
設計上の決定事項、MVP のスコープ、守るべき規約、受け入れ基準をまとめています。
**作業を始める前に必ず全文を読んでください。**

---

## 1. プロジェクト概要

**flooding-web-search** は、中央検索サーバーを持たない P2P 分散 Web 検索ネットワークのノード実装です。

- 各ピアは **自分の索引だけ** を持つ（Bleve, BM25）。索引やレコードを他ピアと複製・同期しない。
- ピア間通信は **WebSocket (WSS)**。NAT 内ピアは公開ピアへアウトバウンド接続するだけでよい。
- 検索要求は **公開ピア間で限定フラッディング**（`hops_remaining` 付き転送）し、
  公開ピアは自分に接続中の検索対象ピアへ要求を **1 段だけ押し下げ** る。
- 要求元は各ピアから返った結果を **RRF** で統合し、選択経路の完了状態と検索範囲を提示する。
- 将来、各ピアはクロールした URL を AI（TypeSafe AI の Jev）で固定タクソノミへ分類し、
  DMOZ 型のディレクトリとして保持する（**MVP では対象外**）。

### やらないこと（非目標）

- 一般 Web 検索エンジンの全面代替
- 転置索引の分割配置・複製（YaCy 型の索引分配）
- DHT / libp2p / iroh の採用（Transport 抽象の背後に将来差し替え可能にはしておく）
- 本文全文の配布（共有するのは URL・タイトル・説明・カテゴリ等のメタデータ）

### 設計の出典

本ファイルの「2. 確定事項」は承認済みADRを反映し、矛盾する場合は本ファイルが優先します。
設計を変更したら本ファイルと `docs/` の両方を更新してください。

---

## 2. 確定事項（2026-10-04 時点）

以下は決定済みです。変更する場合は `docs/adr/` に ADR を追加し、本節を更新してください。

| # | 決定 | 備考 |
|---|---|---|
| D1 | 伝搬方式は **リレー間転送（限定フラッディング）**。各ピアは自索引のみを持つ | 索引・レコードの複製はしない |
| D2 | 分類は **クロールしたピアだけ** が呼ぶ。受信側で再分類しない | ADR-0015 |
| D3 | 各ピアは **クロールしないことを選べる**（分類サービス不要） | `fws crawl` を使うかどうか |
| D4 | 各ピアは **検索対象にならないことを選べる**（検索送信のみ） | `serve` フラグ |
| D5 | 言語は **Go**、索引は **Bleve (BM25)**、通信は **WebSocket** | pure Go を維持する |
| D6 | 通信層は `Transport` インターフェースで抽象化する。iroh-go は将来の差し替え候補 | cgo を MVP に持ち込まない |
| D7 | 分類器は `Classifier` インターフェースで抽象化する。Jev・OpenAI・Gemini から選べ、既定は使わない | ADR-0015 |
| D8 | 公開ピアからNAT内の配下ピアへの押し下げは **1 段固定**。公開ピア起点も公開ピア間転送でホップを消費する | NAT内要求元から最初の公開ピアへの送信は消費しない |
| D9 | `partial = !complete`、検索範囲は `coverage="bounded"` | ADR-0001 |
| D10 | 認証は3.0の方向・相手・両nonce・モード・対応機能を含む署名。直接TLSはexporter、信頼プロキシは固定鍵必須。対応版の完全一致 | ADR-0002、ADR-0008 |
| D11 | 公開ピアの接続元は設定した鍵で許可。開発用の無制限許可は隔離WSのみ | ADR-0001 |
| D15 | 参加は`admission.mode`で切り替え、既定は登録なしの`open`。鍵の拒否は再起動なしで反映し、新しい参加者とアドレス範囲ごとに押し下げ先を制限する。評価は手元だけに置く | ADR-0007 |
| D12 | 結果canonicalは表示URLと同じorigin（scheme・ホスト・実効port）に限定し、表示が統合キーと一致する代表を優先 | ADR-0004 |
| D13 | 単発の資源超過は検索単位で記録。送信レート・認証待ち・全フレームを独立制限し、経路別の未使用バイト予約を保護 | ADR-0004 |
| D14 | Send成功とsentはWebSocket書き込み完了で数える。検索期限を送信待ちへ伝播し、失敗・受信破棄をIDと理由付きで観測する | ADR-0005 |
| D16 | 出所ピアは全結果のハッシュの目録に1回署名し、中継ピアと要求元が枠に数える前に検証する。目録にあるのに届かない結果は`partial`。検索した人の鍵は載せない | ADR-0008 |
| D17 | 順位の統合では、`ranking.trusted_peers`の鍵と自分の索引だけをピアごとに加点する。それ以外は同じURLにつき最も良い順位の1件分を全員で1回、重みを掛けて加点し、上位を占める割合も制限する。設定は検索した側の手元だけに置く | ADR-0009 |
| D18 | 除外リストは各ピアが自分の判断で持ち、投入・自索引の検索・中継・統合の4か所に適用する。検証と枠への記録の後に外し、不正には数えない。中継で一部を外すと要求元では`partial`になる。一覧は他のピアへ送らず、ネットワーク全体の削除命令は設けない | ADR-0010 |
| D19 | 管理操作と詳しい状態はループバック限定のAPIに置き、起動ごとの合言葉を求める。公開ポートには加えない。停止は進行中の検索を待ってから接続と索引を閉じる。外部への通知は既定で無効 | ADR-0011 |
| D20 | ライセンスはAGPL-3.0（`AGPL-3.0-only`）。ソースコードの入手先はビルド時に埋め込み、`fws version`・`fws status -detail`・起動ログに出す。公開ポートには加えない。依存を変えたら`THIRD_PARTY_LICENSES.txt`を作り直す | docs/license.md |
| D21 | 日本語の辞書は配布物に入れず、最初の起動時に取得する。版とSHA-256を固定し、違う内容は使わない | ADR-0012 |
| D22 | 検索の期限は時刻と残り時間の両方で送り、受信側は自分の時計で数える。時刻との差は500msまでを通信の遅れ、それを超える分を時計のずれとみなす | ADR-0013 |
| D23 | AIエージェントの窓口は、標準入出力のMCP（`fws mcp`）、合言葉つきで既定では無効のHTTPのMCP（`mcp.listen`）、ループバック限定のHTTP API。MCPのツールは読み取り専用とし、投入・削除・管理操作は出さない。使い方のスキルは`skills/`を正本とし、MCPからも配る | ADR-0014、ADR-0017、ADR-0018 |
| D24 | クロールは別コマンド `fws crawl` がJSONLを書き出すところまでを行う。fwsd は処理を組み込まず、画面の設定に従って別プロセスとして起動する。設定の `crawl` は `false` のまま。分類に失敗したページは書き出さない | ADR-0015、ADR-0022 |
| D25 | AIエージェント用のプラグインは`plugins/`に置き、`scripts/build_plugins.py`で作る。スキルの正本は`skills/`。実行ファイルと、確認を省く設定は入れない | ADR-0019 |
| D26 | 自分が始める検索は、送る前に`fwsd`の中で調べ、止めるか置き換える。守る語と検索語はログにもエラーにも出さない | ADR-0020 |
| D27 | 画面は`fwsd`に組み込み、既定では無効。同じPCだけから、`fws ui`の1回限りのリンクで開く。変更は設定ファイルを書き換えず差分で持つ。公開ピアの接続・提供・巡回は画面から変えない | ADR-0021 |
| D28 | 画面から集めたページは、既定では利用者が確認してから索引に入れる。分類サービスのAPIキーは応答にもログにも出さない | ADR-0022 |
| D29 | `fws start`が、設定の作成、`fwsd`の起動、画面を開くところまでを行う。配布物の起動ファイルはこれを呼ぶだけ。データは利用者の場所に置き、既存の設定は書き換えない | ADR-0023 |

---

## 3. 用語

| 用語 | 意味 |
|---|---|
| ピア (peer) | 本ソフトウェアを動かす 1 プロセス。Ed25519 鍵ペアを持ち、公開鍵が `peer_id` |
| 公開ピア (public peer) | 外部から到達可能なWSS URLを持つピア。直接TLSまたはCloudflare Tunnel/nginx等を利用し、NAT内でもよい |
| NAT 内ピア (private peer) | listen せず、公開ピアへアウトバウンド接続だけするピア |
| 配下ピア (attached peer) | ある公開ピアに現在接続しているピア（公開・NAT 内を問わない） |
| 転送 (forward) | 公開ピアが他の公開ピアへ検索要求を送ること。`hops_remaining` を 1 減らす |
| 押し下げ (push-down) | 公開ピアが配下の `serve=true` なピアへ検索要求を送ること。ホップを消費しない |
| 要求元 (origin) | 検索を開始したピア。結果統合を行う |
| `serve` | 自索引を他ピアからの検索対象として提供するか |
| `crawl` | 自分でクロールして索引を作るか（MVP では常に false） |

### 役割の組み合わせ

| crawl | serve | 呼び方 | 説明 |
|---|---|---|---|
| yes | yes | フルノード | フェーズ 2 |
| no | yes | 提供専用ノード | **MVP の主役**。JSONL 等から投入した索引を提供する |
| yes | no | プライベートクローラ | フェーズ 2 |
| no | no | 純クライアント | 索引を持たず検索送信のみ |

公開 / NAT 内は通信層の属性であり、上の役割と直交します。
公開ピアで `serve=false` かつ索引を持たないものは「純リレー」として振る舞います。

---

## 4. MVP スコープ（フェーズ 1）

### 含む

1. **ノードデーモン `fwsd`**
   - 設定ファイル（YAML）で `public` / `serve` / 接続先公開ピア一覧 / 索引パスを指定
   - Ed25519 鍵の生成・永続化、`peer_id` の導出
   - Bleve 索引（BM25）の作成・オープン
2. **索引投入**
   - JSONL（§7 のディレクトリレコード形式）からの一括投入 CLI `fws ingest`
   - カテゴリ・言語・content_type は省略可（未分類を許容）
3. **Transport (WebSocket 実装)**
   - 公開ピア: WSS listen、`hello` によるピア認証（Ed25519 署名）と役割宣言の受理
   - NAT 内ピア: 設定された公開ピアへ接続・自動再接続（指数バックオフ）
   - 公開ピア同士の相互接続（設定ベースの静的一覧。動的交換はフェーズ 2）
4. **検索ルーティング**
   - 要求元: NAT内なら接続中の全公開ピアへ並列送信 + 自索引検索。公開なら通常の転送・押し下げ上限に従う
   - 公開ピア: 期限・重複・負荷制限の確認 → 自索引検索 → 配下 `serve=true` ピアへ押し下げ → `hops_remaining>0` なら他公開ピアへ転送
   - 重複 `query_id` には即座に `dup` を返し、再検索・再転送しない
   - 結果は逐次返却（`result` を複数回、最後に `done`）
5. **結果統合**
   - 同一originのcanonical_url（それ以外はurl）の正規化で重複排除、信頼設定つきの RRF（ADR-0009）で統合、出所 `peer_id` と経路ホップ数を保持
   - 期限で打ち切り、部分結果であることをフラグで示す
6. **資源制御**（§8 の既定値）
7. **CLI `fws search`** と **HTTP API（ローカルのみ）** `GET /v1/search?q=...`
8. **5 ノード E2E 環境** `deploy/compose/`（公開 P・Q、NAT 内相当 A・B・C）
9. **メトリクス**: クエリあたりの送信件数・受信件数・応答時間・重複数・タイムアウト数（Prometheus 形式 `/metrics`）

### 含まない（フェーズ 2 以降）

- クローラ（robots.txt / RFC 9309、host 単位の間隔・同時数、全ノード合算の domain budget）
- `Classifier` の Jev 実装、ローカル LLM 実装、タクソノミ定義
- カテゴリプロファイルの交換と、それに基づく転送先・押し下げ先の選別
- 公開ピア一覧の動的交換、ブートストラップ
- ベクトル検索（Bleve `vectors` タグは cgo を要するため MVP では無効）
- カテゴリ購読（push フィード）
- Local Takedown / Blocklist の P2P 連携（各ピアが手元で使う除外リストだけを持つ。ADR-0010）
- iroh-go Transport

---

## 5. リポジトリ構成

```
.
├── AGENT.md                 # 本ファイル
├── README.md                # 利用者向け（短く）
├── go.mod                   # module github.com/chinng-inta/flooding-web-search
├── cmd/
│   ├── fwsd/                # ノードデーモン
│   └── fws/                 # CLI（ingest / delete / search / protect / ui / crawl / mcp / keygen / status / health）
├── internal/
│   ├── alert/               # 証明書の監視、任意のWebhook通知
│   ├── admission/           # 参加の受け付け（公開スイッチ、拒否・許可する鍵）
│   ├── atomicfile/          # 途中で壊れないファイルの保存
│   ├── config/              # YAML 設定の読み込み・検証
│   ├── dictionary/          # 日本語の辞書の取得と読み込み
│   ├── exclusion/           # 除外リスト（URL・ドメイン）の読み込みと照合
│   ├── identity/            # Ed25519 鍵、peer_id、署名
│   ├── protocol/            # メッセージ型、protocol_version、エンコード
│   ├── transport/           # Transport インターフェース
│   │   └── ws/              # WebSocket 実装
│   ├── index/               # Index インターフェース
│   │   └── bleve/           # Bleve 実装（BM25、日本語アナライザ）
│   ├── node/                # ルーティング、dedup、資源制御、押し下げ・転送
│   ├── mcpserver/           # AIエージェント用のMCP（fws mcp）
│   ├── merge/               # URL 正規化、RRF
│   ├── classifier/          # Classifier インターフェースと Jev・OpenAI・Gemini の実装
│   ├── crawler/             # fws crawl の巡回、robots.txt、ページの解析、Web全体の巡回の記録
│   ├── crawljob/            # 画面から動かす巡回（起動、予定、確認待ち、APIキー）
│   ├── peering/             # 接続先と提供の、起動し直さない切り替え
│   ├── queryguard/          # 検索語の保護
│   ├── relays/              # 公式の中継の一覧
│   ├── settings/            # 画面で変えた設定の差分
│   ├── webui/               # ブラウザーの画面と、画面だけが使う窓口
│   ├── api/                 # ローカル HTTP API、死活、管理操作、/metrics
│   ├── version/             # ソフトウェアの版
│   └── record/              # ディレクトリレコード型、検証、JSONL 読み書き
├── deploy/
│   ├── quickstart/          # 初めての人向けの構成
│   ├── relay/               # 公開ピアの構成
│   ├── launcher/            # 配布物に入れる起動ファイル
│   └── compose/             # 5 ノード docker-compose と各ノードの設定
├── docs/
│   ├── design.md            # 設計概要
│   ├── getting-started.md   # 初めての人向けの導入手順
│   ├── privacy.md           # 検索語と公開される情報
│   ├── web-ui.md            # 画面で使う
│   ├── content-policy.md    # 配る内容と削除の基準
│   ├── relay.md             # VPSに公開ピアを置く手順
│   ├── agents.md            # AIエージェントから使うときの注意と、ツール・HTTP APIの内容
│   ├── mcp.md               # MCPでつなぐ手順
│   ├── crawl-and-ingest.md  # fws crawl と投入の手順
│   ├── categories.md        # 分類の一覧（正本はtaxonomy/categories.json）
│   ├── license.md           # ライセンスとソースコードの入手先
│   ├── release.md           # 配布の手順
│   ├── operations.md        # 死活、警告、停止、稼働中の更新、状態の一覧
│   ├── protocol.md          # ワイヤプロトコル仕様（§6 を正とし、詳細を書く）
│   └── adr/                 # Architecture Decision Records
├── examples/crawl.yaml      # fws crawl の設定の見本
├── skills/                  # AIエージェントに配るスキル（SKILL.md）の正本
├── plugins/                 # AIエージェント用のプラグイン（scripts/build_plugins.pyで作る）
├── taxonomy/                # 分類の一覧の正本
├── testdata/
│   └── sample.jsonl         # 投入用サンプル（数百件）
└── Makefile
```

### 主要インターフェース（シグネチャは実装時に確定してよいが、責務は固定）

```go
// internal/transport
type Transport interface {
    // 公開ピアとして listen する（NAT 内ピアは呼ばない）
    Listen(ctx context.Context, addr string, h Handler) error
    // 他ピアへ接続する。再接続は実装側の責務
    Dial(ctx context.Context, url string, h Handler) (Conn, error)
}
type Conn interface {
    PeerID() identity.PeerID
    Role() protocol.Role
    Send(ctx context.Context, msg protocol.Message) error
    Close() error
}
type Handler interface {
    OnConnect(Conn)
    OnMessage(Conn, protocol.Message)
    OnDisconnect(Conn, error)
}

// internal/index
type Index interface {
    Upsert(ctx context.Context, recs []record.Record) error
    Delete(ctx context.Context, urls []string) error
    Search(ctx context.Context, q Query) ([]Hit, error)
    Stats(ctx context.Context) (Stats, error)
}

// internal/classifier（MVP は Noop のみ）
type Classifier interface {
    Classify(ctx context.Context, in Input) (Result, error)
}
```

---

## 6. ワイヤプロトコル（MVP, `protocol_version = "3.0"`）

WebSocket text frameにJSONを1件ずつ載せ、全メッセージに`type`を持たせます。詳細は`docs/protocol.md`。本節が正典です。食い違う場合は本節を直してからdocs/を直してください。

### 6.1 接続確立

1. serverは署名した`challenge`（version、peer_id、role、features、server nonce）を送る。
2. clientはchallengeと接続先pinを検証し、独立した32バイト`client_nonce`を生成する。`hello`に両nonce、peer_id、相手を示す`audience`、role、features、sigを含める。
3. serverはhelloを検証し、両nonceとclientのaudienceを含む署名`hello_ack`を返す。
4. clientはackの両nonce、audience、challengeと同じpeer_id/role/features、署名を検証する。

auth_modeはchallenge/hello/hello_ackの必須フィールドで、両端の設定に一致させる。署名は`fws/handshake/v3`＋NUL＋方向タグ・version・両nonce・署名者・相手・role・features・auth_mode・bindingを固定順JSON化したもの。challengeのclient_nonce/audienceは空文字。peer_id、nonce、sigはstrict base64と再エンコード一致で検証する。

認証は5秒以内。auth_modeの既定tls_exporterはfwsd自身でTLS終端し、exporterをbindingに使う。接続側は証明書のCA・期限・ホスト名を常に検証し、固定peer_idの照合はそれに加えて行う。公開ピアはtls_cert/tls_keyの更新を再起動なしで読み込む（ADR-0006）。trusted_proxyを明示するとCloudflare Tunnel/nginx等でTLS終端し、binding=trusted-proxy-v1を使う。接続先は外部WSS・固定peer_id・peers[].auth_mode=trusted_proxyが必須。プロキシを信頼する運用基盤に含め、originは内部WS専用でtrusted_proxiesのCIDRと上書き済み単一IPヘッダを検査する。自動降格はしない。listenは内部IPを明示し、保護されたコンテナ網のワイルドカードはproxy_allow_wildcard=trueを要求する。IPヘッダの複数行・リスト・欠落を拒否する。詳細な設定例はdocs/proxy.md。

開発WSはallow_insecure_wsの隔離環境専用。auth_mode=development、binding=plaintext-developmentを使う。trusted_proxyと併用しない。公開リレーへの許可鍵は従来どおり必要。

```jsonc
// challenge（server → client）
{"type":"challenge","protocol_version":"3.0","auth_mode":"trusted_proxy","peer_id":"ed25519:SERVER_KEY","role":{"public":true,"serve":true,"crawl":false,"url":"wss://relay.example.com/ws"},"nonce":"SERVER_NONCE","sig":"SIGNATURE"}
// hello（client → server）
{"type":"hello","protocol_version":"3.0","auth_mode":"trusted_proxy","peer_id":"ed25519:CLIENT_KEY","role":{"public":false,"serve":true,"crawl":false},"nonce":"SERVER_NONCE","client_nonce":"CLIENT_NONCE","audience":"ed25519:SERVER_KEY","sig":"SIGNATURE"}
// hello_ack（server → client）
{"type":"hello_ack","protocol_version":"3.0","auth_mode":"trusted_proxy","peer_id":"ed25519:SERVER_KEY","role":{"public":true,"serve":true,"crawl":false,"url":"wss://relay.example.com/ws"},"nonce":"SERVER_NONCE","client_nonce":"CLIENT_NONCE","audience":"ed25519:CLIENT_KEY","sig":"SIGNATURE"}
```

未知のバージョンは同じmajorでも拒否する。3.0のみ対応し、非対応版をpolicy violationの`protocol_version`理由で拒否する。2.0以前と互換性はなく、全参加ピアを同時に更新する。

`features`は任意機能の名前の一覧で、省略は空と同じ。知らない名前は無視し、双方にある機能だけを使う。最大32個、各64バイト、`[a-z0-9._-]`で先頭は英数字。必須機能は版で表すので載せない。現時点の一覧は空（ADR-0008）。

同じ鍵の接続は1本だけ採用し、双方向Dialは小さいpeer_idが開始した接続へ収束させる。同方向の認証済み新接続は旧接続を置換し、固定鍵または認証で確認済みの相手の既存接続が生きている間はDialを待機する。policy拒否は当該接続先の最大backoffの50〜100%のequal jitterで再試行し、daemon全体を停止しない。設定した接続先は信頼する公開ピアとして扱い、受信したpublic=trueは`trusted_relays`または固定鍵付き`peers`に限る。`allow_unlisted_relays`は`allow_insecure_ws=true`の隔離デモ専用。

### 6.2 検索

```jsonc
// query（要求元 -> 公開ピア、公開ピア -> 配下ピア、公開ピア -> 公開ピア）
{ "type": "query",
  "query_id": "<ULID>",
  "q": "分散 Web 検索",
  "top_k": 20,
  "deadline": "2026-09-29T13:00:03Z",   // 検索全体の絶対期限（UTC）
  "remaining_ms": 3000,                 // 期限までの残り。時計のずれを補う（任意）
  "hops_remaining": 2,                  // 公開ピア間転送でのみ減る
  "filters": { "lang": ["ja"], "categories": [] } }

// result（受信側 -> 送信側。複数回送ってよい）
{ "type": "result",
  "query_id": "<ULID>",
  "from": "ed25519:...",                 // ヒットを出したピア
  "via_hops": 1,                         // 要求元から見た転送回数（押し下げは加算しない）
  "hits": [ { "url": "...", "canonical_url": "...", "title": "...", "description": "...",
              "rank": 1, "lang": "ja", "categories": ["/Computers/Programming/Go"] } ],
  "manifest": { "hashes": ["<base64 SHA-256>"], "sig": "<base64 Ed25519>" } }  // 全結果の目録。分割した全メッセージに同じものを付ける

// done（この経路からの結果が出尽くした）
{ "type": "done", "query_id": "<ULID>", "from": "ed25519:...",
  "stats": { "local_hits": 5, "forwarded": 1, "pushed_down": 3, "timed_out": 0 } }

// dup（同じ query_id を既に処理済み）
{ "type": "dup", "query_id": "<ULID>" }
```

### 6.3 処理規則

1. `query` を受けたピアは、`deadline` 超過・`query_id` 重複・負荷上限超過のいずれかなら即座に `dup` または `done`（空）を返して終了する。
2. 自索引を検索し、`result`を返す。`serve=false`は外部要求を検索しないが、要求元自身の索引検索は許可する。
3. **公開ピアのみ**: 配下の `serve=true` ピアへ同じ `query` を押し下げる（`hops_remaining` は変更しない）。配下ピアはこれをさらに転送・押し下げしない。
4. **公開ピアのみ**: `hops_remaining > 0` なら、送信元以外の接続中公開ピアへ `hops_remaining - 1` で転送する。
5. 下流（押し下げ先・転送先）から受けた `result` は、目録の署名と結果のハッシュを検証してから枠に数え、`via_hops` を調整して上流へ中継する。目録は変えない。
6. 下流すべてから `done`/`dup` を受けるか `deadline` に達したら、上流へ `done` を送る。
7. `query_id` のキャッシュは `deadline + 30s` まで保持する。
8. 要求元は`deadline`で統合を打ち切る。選択経路が失敗・拒否・取消し・期限切れなく完了した場合に`complete=true`、`partial=false`。検索範囲は常に`coverage="bounded"`。目録にあるのに届かない結果が1件でもあれば`partial=true`とし、件数を`missing_hits`で返す。
9. 署名と合わない結果は、その1通を捨てて`rejected`に数え、直接つながる相手の失敗として記録する。同じ経路で3回続いたら、その検索ではその経路を打ち切る。検証の詳細は`docs/protocol.md`とADR-0008。

### 6.4 `hops_remaining` の意味

- 要求元が設定する初期値（既定2）。公開要求元も初回公開間転送で1消費し、via_hopsへ1加算する。
- 「この公開ピアから **他の公開ピアへ** あと何回転送できるか」。受信時 0 なら転送しない。
- 配下への押し下げでは減らさない。NAT 内ピアは転送に参加しない。

---

## 7. ディレクトリレコード（索引投入・検索結果の共通形式）

```jsonc
{
  "url": "https://example.com/post",
  "canonical_url": "https://example.com/post",   // 省略時は url を正規化して補う
  "title": "…",
  "description": "meta description か要約",
  "lang": "ja",                                   // 省略可
  "content_type": "article",                      // 省略可: article|docs|forum|product|listing|other
  "categories": [                                 // 省略可（未分類）
    { "path": "/Computers/Programming/Go", "p": 0.82 }
  ],
  "quality": 71,                                  // 省略可 0-100
  "content_hash": "sha256:…",                     // 省略可
  "fetched_at": "2026-09-29T00:00:00Z",
  "classifier": { "model": "none", "taxonomy_version": "" },   // MVP は none
  "peer_id": "ed25519:…",                         // 投入したピア。省略時は自分
  "sig": ""                                       // MVP では検証しない（フィールドは残す）
}
```

### Bleve マッピング

| フィールド | 型 | アナライザ / 備考 |
|---|---|---|
| `canonical_url` | keyword | ドキュメント ID にも使う |
| `title` | text | `ja`（kagome。辞書にないカタカナの語は分けた語も加える、ADR-0016）。主言語サブタグがja以外なら `standard` |
| `description` | text | 同上 |
| `lang` | keyword | facet 可 |
| `content_type` | keyword | facet 可 |
| `categories[].path` | keyword | facet 可。階層ごとの prefix 検索を想定 |
| `fetched_at` | datetime | ソート用 |
| `peer_id` | keyword | 出所 |

- スコアリングは BM25（Bleve v2.5+ の `index.scoring = bm25`）。
- 位置情報（term vectors）は **保存しない**（フレーズ検索・ハイライトは MVP 外）。索引を小さく保つ。
- 原文（stored fields）は `title` / `description` / `url` のみ保存する。

### URL 正規化（`internal/urlnorm`、mergeは委譲）

非ASCIIホストをIDNA変換してからスキームとホストを小文字化、既定ポート除去（数値で比較、範囲外は拒否）、パスの`\`を`/`に統一、フラグメント除去、末尾スラッシュの統一、
クエリキーの安定ソートと`utm_*`等の追跡パラメータ除去、非予約文字のpercent復号、escapeの大文字化、dot-segment除去。値なしflag・重複キー内の順序・semicolon・予約文字escapeは保持する。索引キーcanonical_urlを検索結果へ載せ、表示URLと分離する。ASCIIホストもラベル文字・長さ・空ラベルを検証し、underscoreと内部の連続ハイフンは許す。末尾ドットを除き、IPリテラルを正規化する。生UTF-8/空白/不正ASCIIのqueryはpercent encodeする。索引キーでは空の?、空要素だけのquery、追跡値除去後の空queryを省略する（ADR-0003）。不正escapeは投入前に行番号とURL付きで拒否する。

言語フィルタは小文字化したタグの完全一致または指定タグ+「-」のprefixとする。jaはja-JPも含む。結果のcanonical採用は同一origin限定で、正規化表示URLが統合キーと一致する代表を優先する。同一origin内の申告の真正性は保証しない。

新マッピングでは不要な`_all`とtitle/descriptionのdocvaluesを無効化する。schema_version=fws-index/3-urlnorm/3-kagome/2を保存し、無印・非対応の索引は再投入案内を出して拒否する。既存索引は自動削除・移行しない。新しい正規化キーやpostingの最適化を反映するには元JSONLから別パスへ再投入する。

---

## 8. 資源制御の既定値

ルーティング・接続・予算の上限は設定で上書き可能。内部キュー等の固定定数も本節に記載する。値はこの表を正とし、コードの定数には出典として本節を記す。

| 項目 | 既定値 | 適用先 |
|---|---|---|
| `top_k` | 20（上限 50） | 要求元 |
| 検索全体の期限 | 3s | 要求元が `deadline` に設定 |
| `hops_remaining` 初期値 | 2（上限 3） | 要求元 |
| 転送先公開ピア数の上限 | 3 / query | 公開ピア |
| 押し下げ先ピア数の上限 | 20 / query | 公開ピア |
| 新しい参加者への押し下げ | 5 / query | 公開ピア。余っても他の枠は使わない。確認済みの鍵は対象外 |
| 同じIPv4 /24・IPv6 /48への押し下げ | 4 / query | 公開ピア。確認済みの鍵は対象外 |
| 昇格の条件 | 初見から24時間かつ成功20回 | 失敗3以上かつ25%超は後回し。半減期1時間 |
| 相手ピアの記録 | 4096件 / 30日、1分ごとに保存 | 手元だけ。公開ピアは配下と公開ピア、NAT内ピアは公開ピアを記録 |
| 署名と合わない結果 | 同じ経路で3回連続 | その検索の経路だけ打ち切る |
| 対応機能の一覧 | 32個 / 各64 bytes | 接続時 |
| 参加者一覧の確認 | 10秒ごと、最大8MiB | 失敗時は直前の一覧を継続 |
| 守る語 | 1000件、1語256バイト、ファイル1MiB | 自分の検索だけ |
| 接続先をすべて替えるときの待ち | 10s | 新しい接続を待ってから、古い接続を切る |
| 画面を開くリンク / 画面の鍵 | 5分・1回 / 使わずに12時間、各16個 | `ui.listen`を設定したときだけ |
| 画面の要求 | 本文2MiB / 期限45s | 同上 |
| 画面から動かす巡回 | 1回5000ページ、入口200件、Wikipedia 10言語、停止の猶予5s | 同時に1つ。確認待ちが20,000件を超えたら始めない |
| `fws start` | 起動の確認250msごと、番号の候補は8080と8081から各20個 | 設定がないときだけ番号を選ぶ |
| 除外リストの確認 | 10秒ごと、最大16MiB | 失敗時は直前の一覧を継続。除外した分の補充は候補2000件まで |
| 1 IP（IPv6は/64）あたり受信クエリ頻度 | peer_id単位の4倍（20 q/s・burst40） | trusted_relays/peersの鍵は対象外。表満杯時は共有枠 |
| 1 peer_idあたり送信クエリ頻度 | 既定5 q/s・burst10。固定鍵のpeers[].query_rate/query_burstで明示指定 | 相手の受信設定を確認。拒否のみ計上 |
| 1 peer_idあたり受信クエリ頻度 | 未登録5 q/s・burst10、設定鍵は4倍 | 連続8違反で1008/rate_limit |
| 隣接peer_idへの送信クエリ頻度 | 5 q/s・burst10 | 枯渇は検索単位でfailed/rejected |
| 接続全体の受信フレーム頻度 | 512通/s・burst2048、8MiB/s・burst16MiB | 未知/終了IDも計上。1008/frame_rate_limit |
| 同時処理クエリ数 | 32 / ピア | 全ピア |
| 同時に動く自索引の検索 | 32 / ピア（うち4は自分の検索用） | 検索の期限後も、索引の処理が終わるまで枠を返さない。空くのを待つ間も中継は続ける |
| `result` 1 メッセージ上限 | 50 hits / 256 KiB | 全ピア |
| `query_id` キャッシュ TTL | deadline + 30s | 全ピア |
| `query_id` キャッシュ容量 | 10,000 件 | 全ピア |
| WebSocket 受信フレーム上限 | 1 MiB | 全ピア |
| 再接続バックオフ | 1s → 最大60s（ジッタ付き、30s安定後にリセット） | Dial |
| 受信deadlineの最小残り時間 | 50ms | 全ピア |
| 中継の早期終了 | 残り時間の10%、最大50ms手前 | 受信経路。下流へ短縮期限を送る |
| 認証 / 独立した書き込み期限 | 5s / 5s | 接続 |
| Ping間隔 / 応答期限 | 20s / 10s | 接続 |
| writerキュー | 通常64件 / 1MiB、done/dup予約32件 / 64KiB | 単一FIFO。結果の超過はfailedで継続 |
| 検索event/outputキュー | 経路ごとmin(予算,64)件+完了1枠+障害1枠 / output64件+done1枠 | 経路独立・非ブロッキング |
| 接続上限 | 受信128（設定済み鍵予約16）/ outbound16 / peer_idごと1 | 未登録の採用は112。認証待ち32枠は独立 |
| IPごとの接続上限 | 通常採用16 / 設定鍵を含む採用32 / 認証待ち4 | IPv6は/64単位 |
| IPごとの接続確立頻度 | 5/s、burst10 | bucket TTL1分、最大4096 IP。IPv6 /64、満杯時は共有bucket |
| peer_idごとの同時検索 | 4 | ローカル・他の鍵の検索を保護 |
| ローカル検索の予約枠 | 4 / 全体32 | 外部要求は最大28 |
| rateバケットのTTL / 容量 | 1分 / 4096 peer_id | 切断でリセットしない |
| query全体のresult上限 | 512メッセージ / 8MiB / 4096 hits / 128出所 | 有効結果の全体上限。受信試行は子予算へ計上 |
| 出所あたりの結果上限 | top_k、rank重複を除外 | 押し下げ先のfromは接続鍵と一致必須 |
| 索引lock待ち / JSONL行上限 | 1s / 1MiB | CLI・seed |
| 検索語 / フィルタ数 / フィルタ長 | 4096 bytes / 各50 / 512 bytes | query |
| 結果項目のbyte上限 | URL8192 / canonical24576 / title4096 / description65536 / lang512 / categories50個×512 | レコードとwire。JSON化後はフレーム上限も適用 |
| 拒否Warn / 受信policy close待ち | peerあたり1行/s（表満杯は共有）/ 最大1s | 違反数・statsは間引かない。採用枠は待ち前に解放 |
| RRFの定数k / stats各値上限 | 60 / 1,000,000 | 統合・受信検証 |
| 信頼していないピアの加点の重み | 0.9（0より大きく1未満） | 要求元。同じURLは全員で1回 |
| 信頼していないピアだけの結果の割合 | 全体0.5 / 1ピア0.25 | 要求元。`top_k`に掛けて切り上げ。超過は後ろへ回し、枠が余れば埋める |
| HTTPヘッダ / idle / shutdown期限 | 5s / 30s / 1s | HTTP |
| TLS証明書ファイルの再読み込み確認 | 1分以上の間隔、新規TLS接続時 | 直接TLSの公開ピア。失敗時は直前の証明書を継続 |
| 停止時に進行中の処理を待つ上限 | 5s | 全ピア。`limits.drain_timeout` |
| 証明書の警告を始める残り期間 | 有効期間の1/4、最大14日 | 直接TLSの公開ピア。1分ごとに確認。更新の失敗は5分続いたら警告 |
| 警告の繰り返し | ログ1時間 / Webhook 24時間、送信失敗時5分 | Webhookは既定で無効。1回の期限10s |
| 稼働中の投入・削除 | 1回32MiB / 期限5分 | ローカルAPI。合言葉が必要 |
| 準備完了の確認の期限 | 1s | `/readyz` |
| rate掃除間隔 | 1s | query_id期限はmin-heap |

資源拒否はdone.statsへ記録する。子の予算/キュー超過はその経路だけ終了し、兄弟・自索引を継続する。全体結果上限は超過結果を捨てrejectedに計上する。単発レート超過とrate表満杯はdone(rejected)で記録し、成功が挟まらない8回の反復レート違反だけ接続を閉じる。期限切れとノード停止はレート違反に数えない。done受信後の結果は経路・全体予算への計上前に捨てる。採用した検索の資源拒否を黙って落とさずstatsへ記録する。未知・終了済みIDの結果には返信せず、接続全体のフレーム制限へ数える。結果の切捨てはpartial=true。

子の受信試行予算は部分木の規模による重みで全体予算を按分する（最低top_kメッセージ/1出所/top_k×max_result_bytes、設定した全体上限内）。有効結果の全体byte予算には各経路（自索引含む）へmin(max(1, max_result_bytes−1024), 全体byte上限/経路数)を予約する。他の未完了経路の未使用予約を侵食しない。予約を超えた共有分は先着で使い、done/障害/完了で未使用予約を解放する。子の予算超過で接続は切断しない。最大273出所の既定構成でも全出所を返す保証はなく、資源制限の部分結果になり得る。

運用上限はlimitsで設定可能。認証5s、安定判定30s、中継早期終了、経路event最大64件・完了/障害各1枠、認証待ち全体32/IP別4、反復違反8回、制御予約32件/64KiB、output64件+done1枠は内部の固定値とする。設定可能な限界と固定値を区別する根拠はADR-0002〜ADR-0004。

---

## 9. 技術スタックと依存ポリシー

- **Go 1.25 以上**（go.mod/Docker/CIを統一。依存とomitzeroの最低要件1.24とは区別、ADR-0002）。`CGO_ENABLED=0` でビルドできる状態を常に維持する（CI で検証）。
- 索引: `github.com/blevesearch/bleve/v2`（v2.5 以上、BM25）。日本語は Kagome をカスタムアナライザ `ja` として登録する（Bleve v2.5.3 に `analysis/lang/ja` は存在しない）。辞書は埋め込まず、起動時に取得したファイルを読む（ADR-0012）。`kagome-dict/ipa`は試験以外から参照しない。
- WebSocket: `github.com/coder/websocket`（pure Go）。
- ID: ULID（`github.com/oklog/ulid/v2`）。署名: 標準ライブラリ `crypto/ed25519`。
- ログ: 標準ライブラリ `log/slog`（JSON）。メトリクス: `prometheus/client_golang`。
- 設定: YAML（`gopkg.in/yaml.v3`）。
- 依存を追加するときは、AGPL-3.0と両立するライセンスか確かめ、`scripts/third_party_licenses.py`で`THIRD_PARTY_LICENSES.txt`を作り直す。コミットメッセージに理由と代替案を書く。cgo を要する依存は不可。

---

## 10. 開発規約（エージェント向け）

1. **インターフェース先行**。`Transport` / `Index` / `Classifier` を先に定義し、実装はその背後に置く。`node` パッケージは具体実装を import しない。
2. **プロトコルとレコードの変更は慎重に**。`internal/protocol` と `internal/record` のフィールドを変えるときは `docs/protocol.md` を更新し、`protocol_version` を上げる（互換なら minor、非互換なら major）。
3. **既定値はコードに散らさない**。§8 の値は `internal/config/defaults.go` に集約し、コメントで本ファイルを参照する。
4. **テスト**
   - 単体: `go test ./...`。`node` のルーティングは in-memory Transport（`transport/mem`、テスト専用）で、ループ構成（P–Q–R 三角）・重複・期限・`serve=false` 除外を必ず検証する。
   - E2E: `make e2e` で compose の 5 ノードを起動し、A から検索して P・Q・B・C の索引からヒットが返ることを確認する。
5. **ログ**は構造化し、`query_id` / `peer_id` / `hops_remaining` を必ず付ける。検索語本文は `debug` レベル以外に出さない。
6. **エラーは握りつぶさない**。下流の失敗は `done.stats` に反映して上流に伝える。
7. **識別子は英語、コメント・ドキュメントは日本語でよい。** ユーザー向けメッセージも日本語。
8. **コミット**は小さく、プレフィックスは `feat:` `fix:` `docs:` `test:` `refactor:` `chore:`。
9. **秘密情報**（鍵ファイル、将来の API キー）はリポジトリに入れない。`.gitignore` に `*.key` `data/` を含める。
10. **わからないことは推測で実装しない**。本ファイルと `docs/` に答えがない設計判断は、`docs/adr/` に案を書いて確認を求める。

---

## 11. 作業の進め方（推奨順序）

1. `go mod init`、`Makefile`（`build` / `test` / `lint` / `e2e`）、`.gitignore`、CI（`CGO_ENABLED=0 go build ./...` と `go test ./...`）
2. `internal/record` + `internal/merge`（URL 正規化、RRF）— 単体テスト付き
3. `internal/identity` + `internal/protocol`（メッセージ型、エンコード、署名検証）
4. `internal/index/bleve`（マッピング、BM25、日本語アナライザ、ingest）+ `fws ingest`
5. `internal/transport`（インターフェース、`mem` 実装、`ws` 実装）
6. `internal/node`（dedup、資源制御、押し下げ、転送、逐次返却）— `mem` Transport でループ試験
7. `cmd/fwsd` + `internal/api`（ローカル検索 API、`/metrics`）+ `fws search`
8. `deploy/compose/` の 5 ノード環境と E2E
9. `docs/design.md` / `docs/protocol.md` の整備、README

各ステップの終わりに `go test ./...` が通ること。

---

## 12. MVP の受け入れ基準

以下がすべて満たされたら MVP 完了とする。

1. 5 ノード（公開 P・Q、NAT 内 A・B・C。A は P と Q の両方に接続、B は P、C は Q）を compose で起動できる。
2. A から `fws search` を実行すると、A・P・Q・B・C すべての索引からヒットが統合されて返る。`via_hops` と出所 `peer_id` が各ヒットに付く。
3. 公開ピアを 3 台（P・Q・R）の三角に接続した構成で、1 回の検索に対し各公開ピアが自索引を **1 回だけ** 検索し、`dup` が記録される。
4. C を `serve=false` にすると C の索引からヒットが返らず、C からの検索送信は引き続き可能。
5. B を意図的に遅延（例: 10s）させても、A の検索は `deadline` 内に `partial=true` で返る。
6. NAT内要求元の`hops_remaining=0`は直接接続した公開ピアとその配下だけが応答する。公開要求元の0は自身とNAT内配下だけが応答する。
7. `/metrics` でクエリあたりの送信件数・応答時間・重複数・タイムアウト数が取れる。
8. `CGO_ENABLED=0 go build ./...` と `go test ./...` が CI で通る。

---

## 13. 参考資料

- Bleve: https://github.com/blevesearch/bleve
- coder/websocket: https://github.com/coder/websocket
- RFC 3986 (URI), RFC 9309 (robots.txt — フェーズ 2)
- Reciprocal Rank Fusion: Cormack, Clarke, Buettcher (2009)
- YaCy の P2P 検索・レート制限の考え方: https://yacy.net/operation/rwi-index-distribution
- Nostr NIP-01 / NIP-50（リレー連合と購読の参考。採用はしていない）
