# レビュー4の対応（2026-10-04）

対象は[review4-2026-10-04.md](review4-2026-10-04.md)。必要部分の修正をユーザーが承認した。設計は[ADR-0004](../adr/0004-review4-budget-and-origin.md)とAGENT.mdに反映した。

| 残件 | 対応 |
|---|---|
| 1: byte独占 | 経路ごとの未使用予約を保護し、終了時に解放。wireの各項目長を投入レコードと揃える。72KiBのserialized-hit制限は正常レコードを拒否するため不採用 |
| 2: 送信bucket | 相手の受信上限を確認してpeers[].query_rate/query_burstを明示指定。自動4倍にはしない。skipはRejectedだけ。専用metricとdebug理由を追加 |
| 3: 認証待ち飽和 | 受容済みの32/IP4・5秒を維持。最古の追い出しは不採用。公開リレーの相互DialとNAT内ピアへの制約を運用文書へ明記 |
| 4: canonical | 同一scheme・正規化Host（実効portを含む）に限定。parseエラーを確認。HTTP→HTTPSの別名も分ける |
| 5: 配布リンク | 修正要点をdocs直下へ配置。配布文書はignore対象のレビュー原文へリンクしない |
| 6: 索引パス | 既定・同梱設定・E2E生成設定をindex-v3へ統一。bash版の保持手順と使い捨てデモの削除範囲を明記 |
| 7: 可用性・計上 | 期限切れと停止をレート違反に数えない。done後の結果は計上しない。拒否Warnをpeerごとに間引く。受信の採用枠はclose待ち前に解放し、無応答時のTCP closeを1秒で実施 |
| 7: 方針・体裁 | tailnetの明示許可proxy_allow_tailnetを追加。数値ホストはDNS扱いを維持してブラウザ解釈との差を文書化。AGENTのCRLFを復元し.gitattributesを追加。倍率4とフレーム制限は記載済みなので重複追記しない |

ワイヤ2.0、索引版fws-index/3-urlnorm/3-kagome/2を維持。既存volumeと鍵は操作しない。
