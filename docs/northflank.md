# Northflankに公開ピアを置く

TLSを事業者側で終端するPaaSに、公開ピアを置く手順。Northflankの無料プランで2026-12-27に動作を確認した。認証は`trusted_proxy`を使うため、事業者の入口を信頼する構成になる。考え方は[プロキシ公開の設定](proxy.md)を参照。

ホスト名・IPアドレス・鍵は説明用の値。実際の値に置き換える。

```text
ピア ── WSS :443 ──> Northflankの入口（TLS終端） ── 内部の平文WS :8443 ──> fwsd
```

## 始める前に

- 無料プランで選べた地域は、UKとUSAだけだった（2026-12-27に画面で確認）。
- Northflankは、無料枠を本番のアプリケーションに使わないよう案内している（[料金の説明](https://northflank.com/docs/v1/application/billing/pricing-on-northflank)）。止まっても困らない用途で使う。
- 秘密鍵は、ボリューム上でfwsdに作らせる。環境変数やシークレットには置かない。
- 同じ鍵を複数のインスタンスで使えないため、インスタンス数は1にする。

## 手順

1. **サービスを作る。** このリポジトリの`Dockerfile`からビルドするか、ビルド済みイメージを指定する。起動コマンドはイメージの既定（`fwsd -config /etc/fws/config.yaml`）のまま使う。
2. **ポートを公開する。** 8443を、種類をHTTPにして公開する。TLSは入口で終端されるので、fwsdに証明書は要らない。APIの8080は公開しない。
3. **ボリュームを付ける。** 4GB程度のボリュームを`/data`にマウントする。鍵と索引はここに保存される。
4. **設定ファイルを置く。** 次の節の内容を、secret fileとして`/etc/fws/config.yaml`にマウントする。`public_url`には、割り当てられたホスト名を書く。
5. **起動して公開鍵を控える。** ログの`ノード起動`にある`peer_id`を、接続する側に設定する。

**ボリュームを付ける前に作られた鍵は使わない。** `/data`に鍵がなければ、fwsdは起動時に新しい鍵を作る。ボリュームがないと再起動のたびに`peer_id`が変わり、固定鍵で接続する相手から拒否される。ボリュームを付けた後に再起動し、`peer_id`が変わらないことを確認してから配る。

日本語の辞書も`/data`に保存する。ボリュームがないと、再起動のたびにGitHubから取得し直す。

## 設定例

```yaml
public: true
serve: true
crawl: false
auth_mode: trusted_proxy
public_url: wss://relay-b.example.com/ws
listen: 0.0.0.0:8443
proxy_allow_wildcard: true
proxy_client_ip_header: X-Forwarded-For
trusted_proxies:
  - 10.0.0.0/8
  - 172.16.0.0/12
  - 192.168.0.0/16
api_listen: 127.0.0.1:8080
key_path: /data/identity.key
index_path: /data/index-v3
peers: []
```

- `public_url`にポート番号は付けない。外側は443で受ける。
- `proxy_allow_wildcard`は、`0.0.0.0`で待ち受けるために必要。
- `tls_cert`、`tls_key`、`allow_insecure_ws`は書かない。`trusted_proxy`とは併用できず、起動時にエラーになる。
- 参加の受け付け方は、省略すると`open`（登録なしで参加できる）になる。変更する場合は[ADR-0007](adr/0007-open-admission-and-newcomer-limits.md)を参照。
- 他の公開ピアとつなぐ場合は、`peers`に相手を書く。[公開ピア同士をつなぐ](proxy.md#公開ピア同士をつなぐ)を参照。

## 確認

ブラウザで`https://relay-b.example.com/ws`を開く。WebSocketの接続ではないため、必ずエラーになる。表示された文で状態が分かる。

| 表示 | 意味 |
|---|---|
| `WebSocket protocol violation: ...` | 正常。入口からfwsdまで届き、接続元の検査も通っている |
| `remote_address_or_proxy`（403） | 入口のアドレスが`trusted_proxies`にない、または`X-Forwarded-For`が単一のIPではない。どちらかは[ログの`reason`](operations.md#403で断った接続のログ)で分かる |

次に、接続する側の`peers`へ登録する。

```yaml
peers:
  - url: wss://relay-b.example.com/ws
    peer_id: ed25519:ログで確認した公開鍵
    auth_mode: trusted_proxy
```

接続した側で`fws status`を実行し、`connections`が増えることを確認する。

## 残る制約と未確認の点

- **接続元の検査が緩い。** 入口のIPアドレスの範囲を公式文書で見つけられなかったため、`trusted_proxies`に内部アドレス全体を指定している。同じ内部網の別のコンテナからの接続も、入口からの接続として扱われる。
- 公式文書によると、入口は`X-Forwarded-For`を上書きせず、[末尾に追記する](https://northflank.com/docs/v1/application/network/networking-on-northflank)。利用者が自分でこのヘッダを付けると値が複数になり、fwsdは403で拒否する。偽のIPアドレスとしては使われない。
- 数時間以上の連続稼働は確認していない。
