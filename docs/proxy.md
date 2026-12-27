# トンネル・TLS終端プロキシで公開する

プロトコル2.0以降では、公開ピアをNAT内で動かし、Cloudflare Tunnelやnginx等を経由したWSS URLで公開できる。TLS終端プロキシを信頼する運用基盤に含める。通常の直接TLS接続は従来のexporter認証を使う。接続先ごとのモードを明示し、自動的に検証を緩めない。

PaaSに置く場合の具体例は[Northflankに公開ピアを置く](northflank.md)を参照。

## 公開ピア

同じホスト上のnginx/cloudflaredから内部originへ接続する設定例。

```yaml
public: true
serve: true
crawl: false
auth_mode: trusted_proxy
public_url: wss://relay.example.com/ws
listen: 127.0.0.1:8443
api_listen: 127.0.0.1:8080
key_path: data/identity.key
index_path: data/index-v3
trusted_proxies:
  - 127.0.0.1/32
  - ::1/128
proxy_client_ip_header: X-Forwarded-For
# 他の公開ピアから受ける場合はその公開鍵をtrusted_relaysに追加する。
# trusted_relays:
#   - ed25519:実際の公開鍵
```

`allow_insecure_ws`、`allow_unlisted_relays`、`tls_cert/tls_key`は設定しない。cloudflared利用時は`proxy_client_ip_header: CF-Connecting-IP`に変更する。Dockerで別コンテナのプロキシを使う場合は専用内部ネットワークにoriginを置き、信頼するプロキシのIP/CIDRを指定する。originの8443やローカルAPIをホスト外へ公開しない。listen: 0.0.0.0:8443を使う場合はproxy_allow_wildcard: trueを明示する。空hostの:8443は不可。可能ならtrusted_proxiesをプロキシの単一IPに限定し、同じ内部網の別コンテナを信用しない。

**Dockerで単一IPを指定する場合は、プロキシのIPを固定する。** 固定しないと、コンテナの起動順によってIPが入れ替わり、設定を変えていないのに全接続が403（`remote_address_or_proxy`）になることがある。nginxは起動時に`proxy_pass`の名前を引けないと終了するため、originより先に起動した場合にも起動し直しでIPが変わる。

```yaml
services:
  nginx:
    networks:
      default: {}
      origin:
        ipv4_address: 10.250.0.10 # trusted_proxiesには10.250.0.10/32を書く
networks:
  origin:
    internal: true
    ipam:
      config:
        - subnet: 10.250.0.0/24 # 他のネットワークと重ならない範囲にする
```

`fws keygen -out data/identity.key`で出力する公開鍵を接続者へ渡す。鍵を再生成するとpinを更新する必要がある。

## 接続するピア

```yaml
public: false
serve: true
crawl: false
api_listen: 127.0.0.1:8080
key_path: data/identity.key
index_path: data/index-v3
peers:
  - url: wss://relay.example.com/ws
    peer_id: ed25519:接続先が配布した実際の公開鍵
    auth_mode: trusted_proxy
```

外部WSSの証明書はシステムCAで検証する。接続先の認証モードと公開鍵が一致しなければ当該接続先を再試行し、他の接続やローカルAPIは継続する。trusted_proxyのpin省略やws URLは設定エラーになる。

## nginx

同じホストでTLS終端する例。証明書パスとserver_nameを実際の値に変更する。

```nginx
server {
    listen 443 ssl;
    server_name relay.example.com;
    ssl_certificate /etc/nginx/tls/fullchain.pem;
    ssl_certificate_key /etc/nginx/tls/privkey.pem;

    location = /ws {
        proxy_pass http://127.0.0.1:8443;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        # クライアントから届いた値を追加せず、単一IPで上書きする。
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_read_timeout 60s;
    }
}
```

NAT内のnginx自体へ到達するためには、ポート転送・VPN・外向きトンネルなどの経路が別途必要。[WebSocket proxying公式仕様](https://nginx.org/en/docs/http/websocket.html)を参照。

## Cloudflare Tunnel

cloudflaredをoriginと同じホストで動かす場合、公開hostnameのHTTPサービスを`http://127.0.0.1:8443`へ向ける。管理画面で設定するか、管理方式に応じた既存のトンネル設定に以下のingressを加える。

```yaml
ingress:
  - hostname: relay.example.com
    service: http://127.0.0.1:8443
  - service: http_status:404
```

公開ピアはCF-Connecting-IPを使用する設定にする。Cloudflare側でWebSocketを有効にし、daemonへ渡るこのヘッダを削除・改変するWorkerやTransformを置かない。[Tunnelの外向き接続](https://developers.cloudflare.com/reference-architecture/architectures/load-balancing)、[CF-Connecting-IP公式仕様](https://developers.cloudflare.com/fundamentals/reference/http-headers#cf-connecting-ip)を参照。

複数行・カンマ区切り・欠落したIPヘッダは拒否する。同一の秘密鍵を複数インスタンスで共有しない。正当な再接続の置換は許可し、同一鍵の置換はログへ警告する。

MVPはプロキシ内部での改ざんを防ぐアプリ層暗号化を提供しない。TLS終端の運用基盤を信頼できない場合は直接TLSモードを使う。

## 公開ピア同士をつなぐ

直接TLSの公開ピア（以下R）と、プロキシでTLSを終端する公開ピア（以下U）をつなぐ例。両方の`peers`に相手を登録する。

`peers`の`auth_mode`には、自分ではなく**接続先の方式**を書く。

Rの設定:

```yaml
auth_mode: tls_exporter # R自身の方式
peers:
  - url: wss://relay-b.example.com/ws
    peer_id: ed25519:Uの公開鍵
    auth_mode: trusted_proxy # 接続先Uの方式
```

Uの設定:

```yaml
auth_mode: trusted_proxy # U自身の方式
peers:
  - url: wss://203.0.113.10:8443/ws
    peer_id: ed25519:Rの公開鍵
    auth_mode: tls_exporter # 接続先Rの方式
```

互いに接続を始めても、残る接続は1本になる。

片方だけに登録した場合、登録していない側が`untrusted_public_peer`を理由に接続を拒否する。登録した側は30〜60秒の間隔で再試行を続けるので、もう片方にも登録して設定を反映すれば、自動でつながる。

Docker Composeの`configs`に設定を直接書いている場合、内容を変えて`up -d`を実行しただけでは反映されない。設定はコンテナの起動時に渡されるため、いったん止める。次は、サービス名が`relay`の例。

```sh
docker compose stop relay
docker compose up -d --no-deps relay
```

止めている間、そのピアを通る検索はできない。NAT内ピアは、起動後に自動で再接続する。

## Tailnet originと接続運用

CGNAT帯100.64.0.0/10は既定では内部originに許可しない。管理するtailnetの具体的IPへbindする場合だけ`proxy_allow_tailnet: true`を指定する。trusted_proxiesには実際のプロキシIP/CIDRを指定し、tailnet ACL等でoriginへの接続元を制限する。このフラグはCGNAT網全体の安全性を保証しない。

公開リレー同士は、両方のpeersに相手の固定鍵とURLを設定し、相互Dialを構成する。outbound枠は認証待ち32枠と独立しているため、受信認証待ちの飽和時にも別方向から再接続できる。NAT内ピアの新規受信経路にはこの回避がない。既存の接続を維持する運用も必要。

認証期限5秒と認証待ち全体32/IP別4は維持する。無条件に最古の握手を追い出す方式は採用しない。継続的な多IPの飽和はMVPで受容する制約で、実機で遅延と負荷を確認して期限を再評価する。
