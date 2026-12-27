# 再レビュー修正の対応記録

対象: [review2-2026-10-04.md](review2-2026-10-04.md)。ユーザー承認に基づき、U1はCloudflare Tunnel/nginxなどのTLS終端を許可する方針で修正した。設計変更は[ADR-0002](../adr/0002-proxy-and-review2.md)、構成手順は[proxy.md](../proxy.md)。

| 項目 | 対応 | 検証 |
|---|---|---|
| 1 接続先のpolicy拒否でdaemon終了 | Dialは接続先単位で最大backoff再試行。mainの致命エラー経路からDialを分離 | 拒否中もDialが生存。実nginxのpin不一致中もdaemon/APIとローカル検索が継続し、pin修正後に回復 |
| 2 子が検索全体を取消せる | 子別の予算・8件キュー・障害通知枠・公平な処理。超過は子だけ終了。親の送信詰まりはresultを捨てfailedで継続 | 空result513通でも正常な兄弟と自索引を保持。親キュー詰まりでも期限を待たずdone |
| 3 既定fanoutと全体予算 | 部分木の重みによる子予算、全体上限の超過はrejectedとして切捨て。上限を単に増やさない | 273出所の入力で切捨てを記録し、別の正常な経路を受理 |
| 4 canonical統合の退行 | Hitへdocument ID由来のcanonical_url。RRFはcanonical優先、表示URL保持 | 異なる表示URLの2ピアを1件へ統合。実WSでは5索引を1件・5sourcesへ統合 |
| 5 ASCIIホストのIDNA誤拒否 | ASCIIは小文字化のみ、非ASCIIはLookup変換 | underscore・Googlevideo形式の---ホストが投入可能 |
| 6 記号アルファベットの除去 | Kagomeの記号でもアルファベット分類は残す | Ｃ言語・α・β版・分散 Web 検索。言語/版だけの文書への過剰一致を防ぐ |
| 7 query正規化 | 生UTF-8/空白とpercent表現を統合。空の?は保持 | 表現違いの等価性と空query delimiterの非統合 |
| 8 既存索引の版 | schema_versionを作成時に保存。無印/不一致は案内付きで拒否 | 旧キー入りの無印索引を拒否し、既存の1レコードを保持 |
| 9 言語タグ | 保存/フィルタを小文字化、主言語jaはKagome。analyzerフィールドで検索枝を分離 | ja-JPの形態素検索、en-US/EN-usフィルタ。実WS地域言語フィルタ |
| 10 接続置換と相互Dial | 同方向の認証済み新接続で旧を置換。異方向は小さい鍵の開始側へ収束。既存相手が生存中は待機 | 実WS同方向置換、pinあり/なし相互Dialの収束・再認証の反復停止 |
| 11 doneの送信 | done/dupに32件/64KiB予約。通常結果と単一FIFO | 通常枠が満杯でもdone受理、先行resultを追い越さない |
| 12 枠の占有 | inbound128とoutbound16を分離、設定鍵の採用予約16、鍵あたり同時検索4、IP接続確立レート | 受信満杯でもoutbound採用、未登録鍵は予約を占有しない。IPレート・鍵別同時数・ローカル枠 |
| 13 その他 | policy closeをCloseNowより先に送信、レート超過の接続切断、WireBytesで重複Marshal削減、三角Q設定の空振り修正、pycache削除/ignore、依存説明訂正/tidy | session1008と理由、署名が正しくても宛先違いを拒否、応答するPingの正例、実WS三角、build/test/vet/gofmt/race、go mod verify |
| U1 プロキシ公開 | 明示trusted_proxy。外部WSS/固定peer_id必須、信頼CIDRと単一IPヘッダ、認証モード署名と自動降格禁止 | TLS終端Goプロキシと実nginx。pin省略/不一致・直接TLSモードの混同・偽装プロキシを拒否 |
| U2 バージョン | 2.0完全一致を継続。未知minorを安易に受理しない | 旧版/未知minor拒否 |
| U3 正典・内部値・Go | AGENT優先規則と認証JSON例を復元。固定内部値はADRで明記。Go1.25を維持 | AGENT/defaults/protocolの照合、既存go.mod/Docker/CIとの統一 |

## 採用しなかった提案・残る範囲

- 空の`?`を消す提案は採用しない。RFC 3986 §6.2.3はquery不在と空queryを無条件に等価としない。
- 未知minorの自動受理、Go1.23への復帰、内部キュー全体の設定化は採用しない。根拠はADR-0002。
- 既定の最大273出所すべてを必ず返す保証はしない。資源上限による切捨てはpartialとして示す。
- 設定済み鍵の受信予約枠も、認証中の一時占有を完全に防ぐ仕組みではない。強いSybil耐性・公開参加の審査・結果のエンドツーエンド署名はMVP外。
- プロキシモードはTLS終端の運用基盤を信頼する。Cloudflareの実アカウント/実インターネットNAT経由の試験は実施していない。実nginxとTLS終端プロキシを使った同じ通信構成は検証した。
- GitHub CIは手動commit/push前のため未実行。同じbuild/test/lint/race/E2EをローカルDockerで実行した。

## 更新時の扱い

プロトコル2.0は1.0/0.2と非互換。全ピアを更新する。秘密鍵は継続利用できる。古い索引は削除せず、元JSONLから別index_pathへ再投入し、新パスを設定する。Cloudflare/nginx構成は公開URLをWSSにし、peers[].auth_modeとpeer_idを両方設定する。
