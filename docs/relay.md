# VPSに公開ピアを置く

グローバルIPアドレスを持つサーバーに、Dockerで公開ピア（中継）を1台置く手順。TLSはfwsd自身が終端する。TLSを事業者側で終端する場合は、[Northflank](northflank.md)か[プロキシ公開の設定](proxy.md)を参照。

## 1. 準備する

- DockerとDocker Composeを入れる（[公式の手順](https://docs.docker.com/engine/install/)）。
- 8443/TCPへの接続を許可する。事業者側のファイアウォールも確認する。Dockerのポート公開は[UFWのルールを迂回する](https://docs.docker.com/engine/network/packet-filtering-firewalls/#docker-and-ufw)ので、UFWの設定だけで接続元を絞れるとは考えない。
- 時計を合わせておく。検索は時計がずれていても動くが、相手がこの対策の入っていない版だと、2〜3秒のずれで検索が期限切れになる。証明書の検証とログの時刻にも、正しい時計が要る。

以下は、このリポジトリの`deploy/relay`で実行する。

## 2. 証明書を置く

[公開ピアの証明書](tls-certificates.md)の手順で取得し、`tls/server.crt`と`tls/server.key`に置く。鍵は、コンテナの利用者（GID 10001）が読めるようにする。

```sh
chown root:10001 tls tls/server.key
chmod 750 tls
chmod 640 tls/server.key
```

## 3. 設定して起動する

[見本](../deploy/relay/config.example.yaml)をコピーし、`public_url`を自分のドメイン名かIPアドレスに書き換える。

```sh
cp config.example.yaml config.yaml
docker compose run --rm --no-deps relay fws keygen -out /data/identity.key
docker compose up -d
docker compose exec -T relay fws status
```

`keygen`が表示する`ed25519:`で始まる値が、このピアの公開鍵。接続する人には、`public_url`とこの公開鍵を伝える。秘密鍵は渡さない。鍵を失うと接続する人全員に設定を直してもらうことになるので、[鍵をバックアップする](getting-started.md#公開ピアの鍵)。

## 4. 外から接続する

別の場所にあるピアの設定に、次のように書く。

```yaml
peers:
  - url: wss://relay.example.com:8443/ws
    peer_id: ed25519:公開ピアの公開鍵
    auth_mode: tls_exporter
```

接続した側の`fws status`で`connections`が1になれば、つながっている。索引を持つピアがほかに接続していれば、検索結果が返る。

## 5. 連絡先を載せる

公開ピアを動かす人には、**接続先と公開鍵を案内する場所に連絡先を載せ、削除の依頼に対応することをお願いしたい。** 中継する結果には、他の人のピアの情報も含まれる。このプロジェクトの運営者が、他の人のピアや中継から情報を消すことはできない。

特定のページやサイトは、[除外リスト](exclusion-list.md)で中継の対象から外せる。判断の例は[配る内容と削除の基準](content-policy.md)を参照。

## 次に読むもの

- 公開ピア同士をつなぐ：[プロキシ公開の設定](proxy.md#公開ピア同士をつなぐ)
- 参加できる人を絞る：[ADR-0007](adr/0007-open-admission-and-newcomer-limits.md)
- 死活の確認、停止、更新：[運用](operations.md)

`docker compose down -v`は、鍵と索引を消す。停止や更新には使わない。
