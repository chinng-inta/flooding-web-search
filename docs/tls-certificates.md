# 公開ピアの証明書

直接TLSの公開ピアには、公的CAの証明書を使う。接続側はOSの信頼ストアで検証するため、CAや証明書の配布は不要。理由は[ADR-0006](adr/0006-public-ca-certificate-reload.md)を参照。

以下はLet's EncryptとCertbotの例。Let's EncryptのIPアドレス証明書は、`shortlived`プロファイル（有効期間160時間）でだけ発行される。更新の自動化が前提になる。

## 前提

- Certbot 5.4以上。Ubuntu 24.04のaptの版は古いため、公式の案内に従って導入する。
- 取得と更新のたびに、CAから公開ピアの80/TCPへ届くこと。事業者側のファイアウォールも確認する。
- 発行した証明書は公開ログ（Certificate Transparency）に載り、IPアドレスやドメイン名が公開される。

## 取得

80番を使うサービスがなければ、`--standalone`でCertbot自身が応答する。203.0.113.10は実際のIPアドレスに置き換える。最初は`--staging`を付けて試し、成功後に外して本番の証明書を取得する。

```sh
certbot certonly --staging --standalone --preferred-profile shortlived --ip-address 203.0.113.10
```

ドメイン名を使う場合は、`--preferred-profile`と`--ip-address`の代わりに`-d relay.example.com`を指定する。

## fwsdへの受け渡し

Certbotの秘密鍵はrootだけが読める。Certbotのdeploy hookで、fwsdの実行ユーザーが読めるディレクトリへ複製する。次はDocker版（コンテナのGID 10001）の例。`/etc/letsencrypt/renewal-hooks/deploy/fws.sh`に置き、実行権限を付ける。

```sh
#!/bin/sh
set -eu
dir=/opt/flooding-web-search/deploy/relay/tls  # 自分の配置に合わせる
install -d -m 0750 -o root -g 10001 "$dir"
install -m 0640 -o root -g 10001 "$RENEWED_LINEAGE/privkey.pem" "$dir/server.key"
install -m 0644 -o root -g 10001 "$RENEWED_LINEAGE/fullchain.pem" "$dir/server.crt"
```

deploy hookは取得・更新の成功時に実行される。初回取得の後に、2つのファイルがあることを確認する。

コンテナには**ディレクトリごと**読み取り専用でマウントする。ファイル単体のbind mountでは、置き換え後の新しいファイルがコンテナから見えない。

```yaml
volumes:
  - ./tls:/etc/fws/tls:ro
```

```yaml
tls_cert: /etc/fws/tls/server.crt
tls_key: /etc/fws/tls/server.key
```

fwsdは新規TLS接続の際に、1分以上の間隔でファイルを確認し、変わっていれば切り替える。成功時は「TLS証明書を再読み込み」、失敗時は「TLS証明書の再読み込みに失敗」をログに記録する。失敗中は直前の証明書を使い続ける。

期限が近いときと、更新の失敗が続いたときは、警告を出す。外部へ通知する設定は[運用](operations.md#証明書の警告)を参照。

## 接続側

`SSL_CERT_FILE`で試験用CAを指定している場合は、外す。指定したままではOSの信頼ストアが使われず、公的CAの証明書を検証できない。

`peers`の`peer_id`は引き続き固定できる。証明書の検証に加えて、相手の鍵も照合する。
