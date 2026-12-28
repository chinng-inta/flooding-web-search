# ワイヤプロトコル3.0

WebSocket text frameごとにJSONを1件送る。全メッセージにtypeを持たせる。未知バージョン、未知メッセージ種別、binary frameは拒否する。3.0だけを実装し、2.0以前と互換性はない。同じmajorでも未知版を拒否する（ADR-0002）。版を上げずに足す任意機能はfeaturesで示す（[ADR-0008](adr/0008-signed-result-manifest.md)）。

## 接続確立

1. serverはtype=challenge、protocol_version、peer_id、role、features、auth_mode、nonce、sigを送る。
2. clientは署名challenge、公開role、認証モードと接続先pin（trusted_proxyは必須）を検証する。独立した32バイトclient_nonceを生成し、helloにprotocol_version、auth_mode、peer_id、role、features、nonce、client_nonce、audience=serverのpeer_id、sigを含める。
3. serverはhelloの方向、version、両nonce、audience、鍵署名を検証し、hello_ackにprotocol_version、auth_mode、同じ両nonce、serverのpeer_id/role/features、audience=clientのpeer_id、sigを返す。
4. clientはackの方向、version、両nonce、audience、challengeと同じpeer_id/role/features、署名を検証する。認証は5秒以内。

peer_idは`ed25519:`＋標準base64の32バイト公開鍵。nonce/client_nonceは32バイト、sigは64バイトの標準base64。すべてStrict decoderと再エンコード一致で正規形を要求する。秘密鍵ファイルは32バイトseedで、既存鍵を継続利用できる。

署名対象はASCII `fws/handshake/v3`＋NUL＋以下をGo encoding/jsonで固定順、空白なしのUTF-8へシリアライズしたもの。

```json
{"type":"hello","protocol_version":"3.0","server_nonce":"...","client_nonce":"...","signer":"ed25519:client-key","audience":"ed25519:server-key","role":{"public":false,"serve":true,"crawl":false},"features":[],"auth_mode":"tls_exporter","binding":"..."}
```

roleはpublic/serve/crawlのboolを必ずその順で含め、urlが空でなければ末尾にurlを追加する。challengeのclient_nonce/audienceは空文字。signerは署名者のpeer_id。bindingは接続のTLS exporter（ラベル`EXPORTER-fws-handshake-v1`、context=nil、32バイト）の標準base64。署名の方向タグはchallenge/hello/hello_ackを区別する。featuresは送った一覧をその順のまま入れ、省略した場合は`[]`とする。

featuresは任意機能の名前の一覧。最大32個、各64バイト以下、`[a-z0-9._-]`で先頭は英数字。書式が不正なら認証を拒否する。知らない名前は無視し、双方の一覧にある機能だけを使う。結果の署名などの必須機能は版で表すので載せない。現時点で定義した機能はなく、一覧は空。

直接TLSはauth_mode=tls_exporter。TLS終端プロキシはtrusted_proxyを両端で明示し、binding=trusted-proxy-v1を用いる。外部WSSと接続先peer_id固定が必須で、TLS終端プロキシを信頼する。originはtrusted_proxies CIDRと上書き済み単一IPヘッダを検査する内部WS専用。署名にはauth_modeも含み、ワイヤのモードを照合する。失敗時に自動降格しない。構成例は[プロキシ公開](proxy.md)。

隔離開発WSはauth_mode=development、binding=plaintext-development。allow_insecure_wsで明示許可し、trusted_proxyとは併用しない。

非対応版はclose code 1008、理由protocol_version。認証不正も1008に理由を付ける。同一peer_idは1接続に制限し、双方向Dialは小さいpeer_idが開始した接続へ収束させ、異方向の重複側は1013で閉じる。同方向の認証済み新接続は旧接続を置換する。固定鍵または認証で確認済みの相手の既存接続が生きていればDialは待機する。policy拒否は接続先ごとの最大backoffの50〜100%のequal jitterで再試行し、daemon/APIを停止しない。public=trueの受信接続はtrusted_relaysまたはpeersに固定した鍵を要求する。設定した接続先へ開始した接続は信頼した公開リレーとして扱う。allow_unlisted_relaysは隔離開発WS専用。拒否した鍵、またはallowlistで許可していない鍵は、認証後に1008/not_admittedで閉じる（[ADR-0007](adr/0007-open-admission-and-newcomer-limits.md)）。停止するピアは、進行中の検索を終えてから1001/shutting_downで閉じる。

## 検索と結果

| type | フィールド | 意味 |
|---|---|---|
| query | query_id, q, top_k, deadline, remaining_ms, hops_remaining, filters | ULID、検索語、件数、UTC絶対期限、期限までの残り（ミリ秒、任意）、公開間の残ホップ、lang/categories配列 |
| result | query_id, from, via_hops, hits, manifest | 索引を持つ出所ピア、経路転送数、順位付き結果、全結果の目録と署名 |
| done | query_id, from, stats | この経路からの結果が完了 |
| dup | query_id | 初回受理済みなので即時完了 |

```json
{"type":"query","query_id":"01K6PMAAAA0000000000000000","q":"分散 Web 検索","top_k":20,"deadline":"2026-10-04T00:00:03Z","remaining_ms":3000,"hops_remaining":2,"filters":{"lang":["ja"],"categories":["/Computers"]}}
```

ゼロ値の構造体・deadline・statsなどは無関係なメッセージから省略する（Go 1.25のomitzero）。hops_remaining、via_hops省略は0、role省略は全false、stats省略は全0、filters省略はフィルタなし。

deadlineは送信元の時計で書く。remaining_msは、送信元がフレームを書き込む直前に数えた残り時間。受信側は次の範囲に収めた値を自分の時計での残り時間とし、以後は自分の時計だけで数える（[ADR-0013](adr/0013-remaining-time.md)）。

```text
上限 = remaining_ms
下限 = remaining_ms − min(500ms, remaining_ms ÷ 4)
残り = deadline − 受信時刻 を、下限と上限の間に収めた値
```

時計が合っていれば残りはdeadlineどおりになり、ずれていても縮むのは下限までとなる。remaining_msがない、または0以下なら、deadlineをそのまま使う。中継は自分の時計でdeadlineとremaining_msを書き直して子へ送る。remaining_msは3.0に後から加えた任意フィールドで、知らないピアは無視する。deadlineは引き続き必須。

query_idは厳密なULID、qは非空かつ4096バイト以下、top_kは1〜50、hops_remainingは0〜3。過去期限にはtimed_out付きdone、残り50ms未満・無効・負荷超過・キャッシュ満杯にはrejected付きdoneを返す。採用済みIDはdup。受信レートはpeer_idごとのtoken bucketで、切断後も1分保持する。設定鍵の受信rate/burstは4倍。単発超過とrate表満杯はdone(rejected)を返し、成功が挟まらない8回の違反で1008/rate_limitを送る。隣接鍵への送信にも5/s・burst10を適用し、枯渇した子はその検索だけrejectedに計上する（failedには重複計上しない）。相手で自分の鍵が設定済みで受信上限を確認できた場合、固定鍵付きpeers[].query_rate/query_burstで送信上限を明示指定できる。自分側の鍵登録だけで自動的に4倍にはしない。期限切れ・停止中の要求はレート違反に数えない。鍵あたり同時4検索、採用済み受信128枠（設定鍵予約16）、独立outbound16枠、独立認証待ち32/IP別4枠、IPの接続確立5/s・burst10で制限する。中継はローカルtimeoutで期限をクランプし、受信時の期限より最大50ms・残り時間の10%手前で終了する。子にも短縮した期限を送る。query_idキャッシュは早期終了前の採用期限+cache_graceまで保持する。

NAT内要求元は接続中の公開ピアへ初回送信し、ホップを消費しない。公開要求元も通常の転送規則に従い、hops>0の場合のみ公開ピアへhops-1で送信し、上限は3。押し下げはNAT内のserve=trueピアへ1段だけ、上限20。NAT内受信ピアは転送しない。選択順はquery_idとpeer_idのSHA-256で決め、固定順位による恒常的な除外を避ける。

hitsはurl/canonical_url/title/description/rank/lang/categories。索引のscoreはピア間で比べられず統合にも使わないため送らない。表示urlは投入されたURLを保ち、重複排除には同一origin（scheme・ホスト・実効port）のcanonical_url、それ以外はurlの正規化を使う。出力canonical_urlは実際の統合キーを示す。別originの申告だけで他サイトのスコア・出所を借用させない。同一origin内の申告の真正性は保証しない。不正canonical_urlはresult全体を拒否する。HTTP→HTTPSや異なるportのcanonicalは表示URLへ戻す。通常portの明示と省略は同一originとして扱う。rankは出所ピアの1始まり順位。via_hopsは公開間の転送に限って上流側で1加算する。公開要求元からの初回転送も1。NAT内要求元の初回接続と押し下げは0。出所ごとのrank重複やtop_k超過は捨て、拒否をstatsへ記録する。

NAT内配下からのfromは認証された接続のpeer_idと一致、via_hopsは0を要求する。選択した子からだけ結果を受ける。公開リレーが中継する出所と内容は、次の節の目録で検証する。1メッセージ50 hits/256KiB、query全体512メッセージ/8MiB/4096 hits/128出所。不正・空・重複メッセージと未知JSONフィールドも子ごとの受信予算へ数える。予算は部分木の重みによって按分し、最低top_kメッセージ/1出所/top_k×max_result_bytesを全体上限内で許す。子の受信予算超過は当該経路をfailed/rejectedで終了し、その超過だけで接続は閉じない。全体byte予算には経路（自索引含む）ごとにmin(max(1, max_result_bytes−1024), 全体byte上限/経路数)の予約を置く。他の未完了経路の未使用予約を差し引いた共有分まで受理し、超過はrejectedとして捨てる。done/障害/完了で予約を解放し、既に受理した結果の計上は維持する。done後のresultは予算に計上しない。全体上限の超過は結果を捨てrejectedへ記録し、兄弟と自索引を継続する。既定の最大273出所も資源上限によるpartialとなり得る。

statsはlocal_hits, forwarded, pushed_down, sent, received, duplicates, timed_out, failed, rejected, cancelled。下流doneの非負整数を加算する（各申告値は100万以下）。期限はtimed_out、親切断・取消し・ノード停止はcancelled、通信/索引/キュー失敗はfailed、資源拒否はrejected。sentとcounterのsent_totalは選択した子へのWebSocket書き込み完了件数。forwarded/pushed_downも完了後に加算する。これは相手アプリケーションでの受理確認ではない。期限時も進行中Sendの終了通知を回収して失敗を記録する。下流doneが届かない経路の完全な集計は保証しない。旧版が混在する場合、旧版の申告するsentは試行件数のままである。

writerは接続ごとの有界キューを使い、呼出元の期限と書き込み上限5秒の短い方を適用する。Sendは実際の書き込み完了または観測可能な失敗まで待つ。未着手の期限切れフレームは送信せず、共有ソケットを維持する。着手済みの書き込みは取消し後に終了まで回収し、不完全なフレームがあり得るため接続を閉じる。doneは中継処理の早期終了前の期限までに送る。即時done/dupの応答も有界の非同期処理にし、共有ソケットのreaderを送信待ちで止めない。done/dupに32件/64KiBの予約枠を設け、単一FIFOで結果の追い越しを防ぐ。読み取りから経路ごとmin(メッセージ予算,64)件のeventキューへ非ブロッキングで配送し、詰まった経路だけをfailedで終了する。完了/障害通知にそれぞれ独立した1枠を持ち、受理済み結果を先に処理する。未使用JSONフィールドをeventへ保持せず、保持する有効結果は検索全体のバイト予算内に収める。親の通常送信枠が満杯なら当該resultだけを捨てfailedに計上し、検索とdoneを継続する。Pingは20秒ごと、応答期限10秒。

`fws_transport_frames_total{direction,stage,message_type,reason}`でread/written/failed/rejected/droppedを記録する。query_idやpeer_idはメトリクスのラベルに含めない。失敗・破棄の構造化Warnとqueryの書き込み・読み取りInfoにはquery_id/peer_id/hops_remainingを付け、検索語・ヒット本文・鍵は含めない。期限切れ要求、未知/終了済みquery_id、接続違い、結果検証/予算/経路キューによる破棄も理由を記録する。受信フレーム自体が解読できない場合はquery_idを確定できないことがある。詳細はADR-0005を参照。

IPv6のIP制限は/64単位で、確立rate表満杯は共有bucketへ落とす。全受信アプリケーションフレームは未知・終了済みquery_idも含め512通/s・burst2048、8MiB/s・burst16MiBを超えたら1008/frame_rate_limitで閉じる。policy closeではHandlerから退役させてからclose応答を待つ。

言語フィルタは小文字化タグの完全一致または指定タグ+「-」のprefix。jaはja-JPも含む。結果フレーム上限やレートを変更する場合は参加ピア間で揃える。

## 結果の目録と署名

出所ピアは、返す全結果（最大top_k件）に1からの連番の順位を付け、全結果のハッシュを順位の順に並べた目録へ1回だけ署名する。結果を分割した場合は、全メッセージに同じ`manifest`を付ける。

```json
{"type":"result","query_id":"01K6PMAAAA0000000000000000","from":"ed25519:source-key","hits":[{"url":"https://example.com/","title":"…","description":"…","rank":1}],"manifest":{"hashes":["base64のSHA-256"],"sig":"base64のEd25519署名"}}
```

署名対象はJSONではなく、次のバイト列。`N(x)`は4バイトのビッグエンディアン整数、`T(s)`はN(UTF-8のバイト数)＋UTF-8の文字列、`L(a)`はN(個数)＋各要素のT。固定文字列の末尾のNULも含める。省略した項目は空文字列または0個とする。

```text
結果のハッシュ     = SHA-256("fws/result-hit/v1\0" + N(rank) + T(url) + T(canonical_url) + T(title) + T(description) + T(lang) + L(categories))
検索条件のハッシュ = SHA-256("fws/query/v1\0" + T(q) + N(top_k) + L(filters.lang) + L(filters.categories))
署名対象           = "fws/result-manifest/v1\0" + T(query_id) + 検索条件のハッシュ(32) + 出所の公開鍵(32) + N(件数) + 結果のハッシュ(各32)
```

固定のテストデータは`internal/protocol/testdata/manifest-v1.json`。Goとは別の実装`scripts/manifest_vector.py`で作った。

via_hops、残ホップ、期限は中継で変わるため含めない。検索した人の鍵はqueryにもmanifestにも載せない。JSONで別の文字に置き換わる不正なUTF-8は、検索の開始時と署名の前に拒否する。

中継ピアと要求元は、自分が受け取ったqueryの条件とfromの鍵で次を確かめる。

1. hashesが1件以上top_k件以下で、各要素とsigが正規形のbase64である。
2. 署名が正しい。同じ目録と署名を検証済みなら省く。
3. 各hitのハッシュが、目録のrank番目と一致する。

検証は、順位・hit数・出所数・全体バイト数の枠に数える前に行う。経路ごとの受信試行の予算には検証前に数える。合わない場合はその1通を捨て、rejectedと理由invalid_signatureを記録し、直接つながる相手の失敗として手元に残す。同じ経路で3回続いたら、その検索ではその経路をfailedで終了する。正しい結果が届けば回数を戻す。接続は閉じない。

同じ出所から内容の違う正しい目録が届いたら、最初に検証できたものだけを使い、他はrejectedとする。別の経路から届いた場合は中継した相手の不正に数えず、同じ経路の中で変わった場合は不正に数える。

中継ピアは残した結果と元のmanifestをそのまま上流へ送る。要求元は、使った目録の件数より届いた結果が少なければpartial=trueとし、差をmissing_hitsで返す。出所の結果が丸ごと届かない場合は検出できない。

公開ピアの手元の記録では、不正な結果と不正な統計だけを失敗に数える。時間切れと予算超過は、その先の配下が原因の場合があるため数えない。

中継ピアは、手元の除外リスト（ADR-0010）に当たる結果を、検証と枠への記録の後に外してよい。残りの結果には元のmanifestを変えずに付ける。残りが0件なら送らない。外した結果はrejectedに数えず、外したことをワイヤでは知らせないため、要求元ではmissing_hitsに入る。出所ピアは目録に署名する前に外し、残りに1からの連番の順位を付ける。要求元が外した結果は、届いているのでmissing_hitsに入れない。

## ローカルAPI

- `GET /v1/search?q=...&top_k=20&hops_remaining=2&timeout=3s&lang=ja&category=/Computers`。lang/categoryは複数指定可。categoryの名前は[カテゴリの一覧](categories.md)を参照。省略値はdaemon設定から取得し、CLIは明示したflagだけを送る。
- `GET /v1/status`: peer_id/public/serve/connections。
- `GET /metrics`: Prometheus text format。
- `GET /healthz`: 応答できれば200。
- `GET /readyz`: 検索を受けられれば200、受けられなければ503と理由。
- `GET /v1/admin/status`: 接続中の相手、理由別の拒否数、版、証明書の状態。
- `POST /v1/admin/records`: 本文のJSONLを索引へ追加・上書きする。最大32MiB。除外リストを設定していれば、省いた件数を`excluded`で返す。
- `POST /v1/admin/records/delete`: `{"urls":["..."]}`を索引から削除する。

`/v1/admin/`は`Authorization: Bearer <合言葉>`を要求し、なければ401を返す。合言葉は起動ごとに作り直す（[運用](operations.md#使える人)、ADR-0011）。

レスポンスはquery_id、hits、partial、complete、coverage、missing_hits、elapsed_ms、stats。completeは選択経路が期限・失敗・取消し・拒否なく終了し、missing_hitsが0の場合true、partialはその否定。coverage="bounded"は全ネットワーク検索を保証しないことを別に示す。要求元自身はserve=falseでも自索引を検索できる。

統合後のhitsにはpeer_id、via_hops、sourcesを付加する。source.rankは出所の順位、source.trustedは検索した側の手元の設定で信頼しているか、hit.rankは統合後の順位。順位は次の順に決め、受信順に依存しない（ADR-0009）。

1. `ranking.trusted_peers`の鍵と自分の索引は、ピアごとに`1/(60+rank)`を加点する。同じ出所が同じURLを複数回返したら、最も良い順位だけを使う。
2. それ以外の出所は、同じURLについて最も良い順位の1件分だけを全員で1回、`untrusted_weight/(60+rank)`として加点する。
3. 点の高い順、同点なら表示URL、統合キーの順に並べる。
4. 信頼する出所のない結果が`max_untrusted_share`または`max_untrusted_peer_share`（`top_k`に掛けて切り上げ）を超えたら、残りの結果の後ろへ回す。枠が余れば元の順で埋めるため、hit.rankの順とscoreの順は一致しないことがある。

表示レコードは正規化表示URLと統合キーが一致するものを優先し、次に信頼する出所、rank/peer_id/経路順で決める。信頼設定はqueryにもresultにも載せない。

APIはループバックIPにだけbindし、HostはループバックIPリテラルに限る。Originは同じhttp scheme/Hostに限り、Sec-Fetch-Siteはnone/same-origin以外を403で拒否する。入力不正400、容量超過429、停止503。WSSでも参加リレーには検索語が見える。

## 結果メタデータの制限（ADR-0004）

長さはUTF-8のdecoded byte数。URL8192、canonical_url24576（URL正規化のpercent展開を許容）、title4096、description65536、lang512。カテゴリは最大50個、各512 bytesで先頭は`/`。投入レコードにも同じ長さ上限を適用する。serialized hitに72KiBの制限は設けない。JSONエスケープ後はmax_result_bytes/max_frame_bytesの制限も適用され、大き過ぎる結果はpartialになる。

URL正規化は数字始まりのDNS名を認め、`127.1`や`2130706433`もDNS名として保持する。MVPはこれらをIPへ再解釈したり取得したりしない。ブラウザでの解釈一致は保証しないため、投入側はIP表記を標準IPv4/IPv6へ統一する。数値ホストを拒否する変更は索引キー規則の更新として扱う。

正規化は、公開前の確認（2026-12-27）で次のように改めた。

- ポートは数値で比べ、先頭の0を除く。65535を超えるポートは拒否する。
- パスの`\`は`/`とみなす（ブラウザと同じ）。`%5C`とクエリの`\`は変えない。
- ホスト名は、小文字にする前にIDNA変換する。`İ`を含むドメインを、ASCIIの`i`を含む別のドメインと同一視しない。IDNAで使えない文字（42文字）を含むホスト名は拒否する。

届いた結果の検査だけは、以前の基準を使う。古い3.0のピアが送る結果を、通ごと拒否して相手の不正に数えないため。新しい基準で正規化できない結果は、検索を始めたピアが統合のときに1件ずつ捨てる。通信形式、署名、索引の版は変えない。ピアは1台ずつ更新でき、再投入も要らない。影響を受けるのは、上の書き方のURLを投入済みの索引だけ。そのURLを投入し直すと新しいキーで追加され、古いキーの文書が残る。
