# 運用

死活の確認、証明書の警告、停止、稼働中の索引の更新、状態の一覧について説明する。設計の理由は[ADR-0011](adr/0011-operations.md)を参照。

どの機能も、既存の設定ファイルのままで使える。窓口は、[画面](web-ui.md)を除いてすべて、`api_listen`のループバックアドレスだけで受け付ける。ピア接続用の公開ポートには何も追加しない。

## 死活の確認

| コマンド | 窓口 | 分かること |
|---|---|---|
| `fws health` | `GET /healthz` | プロセスが応答するか |
| `fws health -ready` | `GET /readyz` | 検索を受けられるか。受けられなければ503と理由を返す |

`-ready`が返す理由は次のとおり。

| 理由 | 意味 |
|---|---|
| `index_unavailable` | 索引を読めない |
| `shutting_down` | 停止処理中 |
| `not_listening` | 公開ピアが待ち受けていない |
| `certificate_expired` | 直接TLSの証明書が期限切れ |

他のピアに接続できているかは、判定に含めない。相手側の障害で、自分のピアまで異常と判定されるのを防ぐため。接続数は`fws status`で確認する。

Dockerでは次のように設定する。

```yaml
healthcheck:
  test: [CMD, fws, health, -ready]
  interval: 5s
  timeout: 2s
  retries: 12
```

Docker単体は、`unhealthy`になってもコンテナを再起動しない。異常時に自動で再起動する仕組みと組み合わせる場合は、`-ready`を外す。証明書の期限切れは、再起動しても直らない。

## 証明書の警告

`tls_cert`を指定した公開ピアは、証明書を1分ごとに確認する。次の場合に、ログへ警告を出す。

- 残り期間が、有効期間の4分の1（最大14日）を切った。160時間の証明書なら残り40時間。
- 期限が切れた。
- 更新されたファイルを、5分以上続けて読み込めない。

ログの警告は、解消するまで1時間ごとに繰り返す。プロキシやPaaSがTLSを終端する構成では、fwsdから証明書が見えないため、警告しない。

### 外部への通知

`webhook_url`を設定すると、同じ内容をJSONでPOSTする。**設定しなければ、外部へは何も送らない。**

```yaml
alerts:
  webhook_url: https://example.com/hook
  certificate_warn_before: 48h   # 省略すると上の既定値を使う
```

- URLは`https`に限る。同じホストで受ける場合だけ、`http://127.0.0.1:...`のようなループバックIPも使える。
- 解消するまで1日ごとに再送する。送信に失敗したら5分後に再試行する。解消したときも1回送る。
- 送る項目は`event`、`severity`、`text`、`peer_id`、`time`。SlackやDiscordなど、独自の形式を求める通知先には、変換する中継が必要。
- 通知はfwsd自身が送る。プロセスやホストが止まったときは送れないので、停止の検知には外部からの監視を使う。

## 停止

`docker stop`などでSIGTERMを受けると、次の順で停止する。

1. 新しい検索と接続を断る。
2. 進行中の検索と索引の更新が終わるのを待つ（`limits.drain_timeout`、既定5秒）。
3. 接続中のピアへ停止を知らせ（close code 1001、理由`shutting_down`）、接続を閉じる。
4. 残っている処理を取り消す。索引への書き込みがすでに始まっていれば、終わるまで待つ。
5. ローカルAPIと索引を閉じる。

検索だけなら、既定では長くても7秒ほどかかる。Dockerでは、強制終了までの猶予を**必ず明示する**。

```yaml
stop_grace_period: 15s
```

`docker run`なら`--stop-timeout 15`、手作業で止めるなら`docker stop -t 15`とする。Dockerの既定は10秒とされているが、3秒ほどで強制終了する環境があった（Docker Desktop）。強制終了されると、進行中の処理が残っている場合に、手順3以降が行われない。

猶予は次のように決める。

| 使い方 | 猶予 |
|---|---|
| 稼働中に索引を変更しない | `drain_timeout`＋5秒以上。既定なら15秒でよい |
| `-live`で変更する | `drain_timeout`＋最大の投入にかかる時間＋5秒以上。上限の32MiBまで使うなら60秒を目安にする |

書き込みは途中で取り消せないため、`drain_timeout`を過ぎても続く。開発機では、31MiBの投入中に止めると、停止まで約12秒かかった。猶予は上限なので、長くしても普段の停止は遅くならない。

検索の期限`limits.timeout`を5秒より長くする場合は、`drain_timeout`も同じだけ延ばす。

待たずに止めたい場合は、もう一度合図を送る。

## 稼働中の索引の更新

`-live`を付けると、ピアを止めずに索引を変更する。検索も続けられる。

```sh
fws ingest -live -config config.yaml -file records.jsonl
fws delete -live -config config.yaml -file records-to-delete.jsonl
fws delete -live -config config.yaml -url https://example.com/old
```

- 入力の形式と検証は、停止中の投入と同じ。1行でも不正なら、何も変更しない。
- 1回の上限は32MiB。それより大きいデータは分ける。
- `-file -`で標準入力から読む。
- 投入の応答の`records`は索引に入れた件数、`documents`は変更後の索引全体の件数。[除外リスト](exclusion-list.md)を設定していれば、省いた件数を`excluded`で返す。削除では、`records`が指定した件数、`removed`が実際に消えた件数。
- 成功の応答は、変更が反映済みであることを示す。反映した後に件数を数えられなかった場合は、`documents`と`removed`を省く。停止と重なって反映前に取り消した場合は、503を返し、何も変更しない。
- 除外リストは、稼働中のピアが読み込んでいるものを使う。

### 使える人

操作には、fwsdが起動のたびに作る合言葉が必要。`key_path`と同じディレクトリの`admin.token`に、所有者だけが読める権限で保存し、正常に停止したときに消す。`fws`は`-config`から場所を調べて読むため、普段は意識しなくてよい。

保存先は`admin.token_file`で変更できる。書き込めない場合は、起動時に警告を出し、管理操作だけを無効にして起動する。

### 定期的な投入に使う場合

データを集めてから投入するまでの例は、[Webクローラーで集めて投入する](crawl-and-ingest.md)を参照。

コンテナへは、ファイルをコピーして投入するか、`docker exec -i ... -file -`の標準入力に渡す。Windows PowerShell 5.1のパイプは日本語を壊すことがあるので、手作業ではコピーする。

## 初期データ（seed_file）

`seed_file`のデータは、**索引を新しく作った後の最初の起動で1回だけ**投入する。以後の起動では投入しないので、`fws delete`で消した文書は戻らない。

- ファイルを書き換えても反映しない。追加と更新には`fws ingest`を使う。
- 除外リストで省いた初期データも、一覧から外した後の再起動では入らない。`fws ingest`で入れる。
- 索引を消して作り直すと、もう一度投入する。
- 設定に`seed_file`がある間は、投入済みでも起動時にファイルを読む。不要になったら設定から消す。

以前の版は、起動のたびに投入していた。以前の版が作った索引は、件数が0でも投入済みとみなす。更新しただけで文書が増えたり戻ったりすることはない。以前の版に戻すと、再び起動のたびに投入する。

## 保存先の重なり

次の場所が他の設定と重なっていると、起動を拒否する。`fws`の`-config`を使う操作も同じ。

- 書き込む場所：`key_path`、`admin.token_file`、`admission.state_file`、`dictionary_file`、`index_path`（中のファイルも含む）
- 比べる相手：上の5つと、設定ファイル、`admission.list_file`、`exclusion.list_file`、`seed_file`、`tls_cert`、`tls_key`

省略した項目は既定の保存先で比べる。相対パス、シンボリックリンク、ハードリンクは、実際の場所で比べる。大文字と小文字だけの違いも、同じ場所とみなす。

## 状態の一覧

```sh
fws status -detail -config config.yaml
```

| 項目 | 内容 |
|---|---|
| `version` | fwsd、通信仕様、Goの版 |
| `ready`、`not_ready_reasons` | `fws health -ready`と同じ判定 |
| `documents` | 索引の件数 |
| `peers` | 接続中の相手の鍵、役割、接続の向き、接続した時刻、通信仕様の版 |
| `rejections` | 起動後の拒否数。`queries`は検索要求、`connections`は接続、`frames`は個々のメッセージで、それぞれ理由別 |
| `certificate` | 直接TLSの証明書の期限と状態 |

この一覧にも合言葉が必要。検索語、接続元のIPアドレス、秘密鍵は載せない。

**相手のソフトウェアの版は表示できない。** 通信仕様3.0に、版を伝える項目がないため。

拒否数は、`/metrics`の`fws_query_rejections_total`と`fws_connection_rejections_total`でも取得できる。

自分の版は`fws version`でも確認できる。Dockerイメージに版を入れるには、ビルド時に指定する。省略すると`unknown`になる。

```sh
docker build --build-arg FWS_VERSION=$(git rev-parse --short HEAD) -t fws:local .
```

## 403で断った接続のログ

公開ピアは、接続元の検査で断ったとき（HTTP 403）に、理由をログへ残す。相手への応答は`remote_address_or_proxy`だけで、詳しい理由は見せない。

```json
{"level":"WARN","msg":"接続を拒否","reason":"untrusted_proxy","remote_ip":"192.0.2.7","suppressed":0}
```

| `reason` | 意味 | 対処 |
|---|---|---|
| `untrusted_proxy` | 直接の接続元が`trusted_proxies`の範囲外 | `remote_ip`が自分のプロキシなら、`trusted_proxies`を直すか[プロキシのIPを固定する](proxy.md#公開ピア)。見覚えがなければ、プロキシを通らずに届いているので、ポートの公開範囲を見直す |
| `client_ip_header_missing` | 接続元IPのヘッダがない | プロキシでヘッダを付ける。`proxy_client_ip_header`の名前も確かめる |
| `client_ip_header_multiple` | ヘッダの値が複数ある | プロキシで、追記ではなく単一のIPに上書きする。追記しかできないプロキシでは、利用者が自分でヘッダを付けた場合にも出る |
| `client_ip_header_invalid` | ヘッダの値がIPアドレスではない | プロキシの設定を直す。ポート番号付きの値も受け付けない |
| `remote_address` | 直接の接続元のアドレスを読み取れない | 通常は起きない |

- **記録するIPアドレス:** `remote_ip`は直接の接続元。プロキシ経由ならプロキシのIPで、直接届いた接続なら相手のIPになる。ヘッダの値は相手が自由に書けるため、記録しない。
- **量の抑制:** 理由ごとに1分間で5件まで。省いた件数は、同じ理由で次に出すログの`suppressed`に入る。その後に拒否がなければ出ないので、総数は`/metrics`の`fws_connection_rejections_total`で確かめる。省いた分の接続元は残らない。

## 以前の版へ戻す

`alerts`、`admin`、`limits.drain_timeout`を書いた設定ファイルは、以前の版では読めない。除外リストの`exclusion`も同じ。戻すときは、これらの項目を消す。索引と鍵はそのまま使える。
