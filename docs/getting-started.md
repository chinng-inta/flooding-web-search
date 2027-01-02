# はじめに

自分のPCでピアを1台動かし、公開中の検索網につないで検索するまでの手順。登録や承認は要らない。ルーターの設定やポートの公開も要らない。

始める前に、[検索語と公開される情報](privacy.md)を読む。**検索語は、見知らぬ参加者のピアにも届く。**

## 公開中の中継

| 中継 | URL | 公開鍵 | `auth_mode` | 位置づけ |
|---|---|---|---|---|
| 米国 | `wss://fws.chinng-lab-srv.app:8443/ws` | `ed25519:dmIiEzv8/PqcFmdlhk6sVORIhnyOHnexqyvc6ViRdGY=` | `tls_exporter` | 主 |
| アジア（東京） | `wss://fws-asia.chinng-lab-srv.app:8443/ws` | `ed25519:MjOiFYTGkqcfS4CnL1ZyFE03b//2t07//9x3BYfkcIo=` | `tls_exporter` | アジアから近い中継。米国の中継とつながっている |
| 英国 | `wss://p01--fws-relay-uk--g8pf8hxt62c6.code.run/ws` | `ed25519:gnQeyOrgrCEJPPQEIwN2LdtnYcTqgf9I4EqepHiMkUQ=` | `trusted_proxy` | 予備。無料の環境で動かしており、予告なく止まることや、なくなることがある |

3つすべてに接続する。どれかが止まっても、残りの中継で検索は続き、復旧すれば自動でつなぎ直す。英国の中継は止まることを前提にした予備なので、英国だけに接続する設定にはしない。

公開鍵は、接続先が本物かを確かめるために使う。このリポジトリ以外で見つけた値は使わない。

## いちばん簡単な始め方

コマンドも設定の編集も使わない方法。v0.1.1までの配布物には、この起動ファイルは入っていない。

1. [Releases](https://github.com/chinng-inta/flooding-web-search/releases)から、自分のOS用のファイルを取得し、**すべて展開する**。
2. 起動ファイルを開く。

   | OS | 起動ファイル |
   |---|---|
   | Windows | `start-fws.cmd`をダブルクリック |
   | macOS | `start-fws.command`をダブルクリック |
   | Linux | 端末で`./start-fws.sh` |

3. 画面がブラウザーで開く。初回は、日本語の辞書（約12MB）の取得を待つ。

検索だけを行う設定で始まり、自分のPCからは何も公開しない。黒いウィンドウ（端末）を閉じると止まる。画面を閉じてしまったら、そのウィンドウでEnterを押すか、起動ファイルをもう一度開く。

実行ファイルに開発元の署名がないため、初回にOSの警告が出る。このリポジトリのReleasesから取得したことを確かめてから進める。

- Windows：「WindowsによってPCが保護されました」と出たら、「詳細情報」から「実行」を選ぶ。
- macOS：一度開いて断られた後、「システム設定」の「プライバシーとセキュリティ」で「このまま開く」を選ぶ（[Appleの説明](https://support.apple.com/ja-jp/102445)）。起動ファイルの後に、`fws`と`fwsd`でも同じ操作が要ることがある。

設定、鍵、索引は次の場所に置く。新しい版に替えるときは、動いているものを止め、新しいフォルダーの起動ファイルを開けば、そのまま引き継ぐ。

| OS | 場所 |
|---|---|
| Windows | `%LocalAppData%\flooding-web-search` |
| macOS | `~/Library/Application Support/flooding-web-search` |
| Linux | `~/.local/share/flooding-web-search` |

起動ファイルの中身は`fws start`で、`-dir`で場所を変えられる。自分で書いた設定を使う場合、設定の中の相対パスは、その場所から数える。うまく動かないときは、この場所の`fws-start.log`を見る。8080番や8081番が使われていると、初回は次の空いている番号を設定に書く。その場合、`fws search`などのコマンドには、設定の`api_listen`の番号を`-api http://127.0.0.1:番号`で付ける。

以下は、Dockerを使う場合と、設定を自分で書く場合の手順。

## 1. 設定ファイルを作る

[見本](../deploy/quickstart/config.example.yaml)をコピーして使う。上の表の中継は、書き込んである。見本は検索だけを行う設定で、自分のPCからは何も公開しない。

## 2. 動かす

### Dockerを使う場合

リポジトリを取得し、見本の`compose.yaml`と同じディレクトリに、`config.yaml`という名前で設定を置く。

```sh
git clone https://github.com/chinng-inta/flooding-web-search.git
cd flooding-web-search/deploy/quickstart
cp config.example.yaml config.yaml
docker compose up -d
docker compose exec fws fws status
docker compose exec fws fws search -q ニュース
```

ブラウザーで使う場合は、次で表示されるリンクを、同じPCで5分以内に開く（[画面で使う](web-ui.md)）。

```sh
docker compose exec fws fws ui -config /etc/fws/config.yaml
```

8081番を他のソフトが使っていると起動に失敗する。その場合は[番号を変える](web-ui.md#見本より前からあるピアで使う)。

WindowsではPowerShellを使う。Git Bashは`/etc/fws/config.yaml`のようなコンテナ内のパスをWindowsのパスに書き換えるため、このページの一部のコマンドが失敗する。Git Bashを使う場合は、先に`export MSYS_NO_PATHCONV=1`を実行する。

### 実行ファイルを使う場合

[Releases](https://github.com/chinng-inta/flooding-web-search/releases)から、自分のOS用のファイルを取得して展開する。設定の`key_path`と`index_path`を、`data/identity.key`と`data/index-v3`に、`ui`の`listen`を`127.0.0.1:8081`に変え、`allow_non_loopback`の行を消す。

```sh
./fwsd -config config.yaml
```

別の端末から検索する。Windowsでは`.\fws.exe`、`.\fwsd.exe`とする。

```sh
./fws status
./fws search -q ニュース
```

ブラウザーで使う場合は、次で表示されるリンクを、同じPCで5分以内に開く（[画面で使う](web-ui.md)）。

```sh
./fws ui -config config.yaml
```

### 日本語の辞書

最初の起動時に、日本語の検索に使う辞書（約12MB）をGitHubから取得し、索引と同じディレクトリに保存する。次からは保存したファイルを読み込み、通信しない。取得できなければ、理由をログに出して終了する。

通信を制限した環境では、別のPCで次を実行し、できたファイルをピアに置いて、設定の`dictionary_file`に場所を書く。

```sh
./fws dictionary -out ipa.dict
```

辞書のライセンスは、このソフトウェアとは別（[ライセンス](license.md#日本語の辞書は配布しない)）。

### 確かめること

- `connections`が3なら、すべての中継につながっている。1か2でも検索はできる。英国の予備が止まっているときは2になる。
- 0のままなら、`docker compose logs fws`か、fwsdを動かしている端末のログを見る。会社や学校の回線では、米国とアジアの中継が使う8443番への接続が止められていることがある。設定を書き換えた場合は、`url`、`peer_id`、`auth_mode`の写し間違いも確かめる。
- `hits`が空でも、`connections`が1以上なら故障とは限らない。その語に合うデータを、つながっているピアが持っていないことがある。別の語でも試す。
- `partial=true`は、一部の結果が欠けていることを示す。期限内に届かなかった場合のほか、短い時間に続けて検索し、送信の上限（既定は1経路あたり毎秒5件、まとめて10件まで）を超えた場合にも出る。間隔をあけて検索し直す。

検索の窓口は、自分のPCの中だけで開く。

```sh
curl 'http://127.0.0.1:8080/v1/search?q=search'
```

Dockerの例では、このURLはコンテナの中でだけ使える。

8080番を他のソフトが使っている場合は、設定の`api_listen`を`127.0.0.1:18080`などに変え、`fws status`などの各コマンドに`-api http://127.0.0.1:18080`を付ける。Dockerの例ではコンテナの中だけの番号なので、変えなくてよい。

## 3. 鍵をバックアップする

初回の起動で作られる`identity.key`は、自分のピアの身元そのもの。32バイトのファイルで、パスワードはかかっていない。

- **なくすと復元できない。** 新しい鍵で動かせるが、別のピアになる。他のピアの記録や信頼の設定は引き継がれない。
- **他人に渡すと、自分になりすまされる。** 鍵だけを取り消す仕組みはない。
- **同じ鍵を2台で同時に使わない。** 後からつないだ方が、先の接続を切る。

検索だけに使うなら、バックアップしなくても困らない。データを提供するピアと公開ピアでは、必ず行う。

Dockerの場合：

```sh
docker compose cp fws:/data/identity.key ./identity.key
```

実行ファイルの場合は、`key_path`のファイルをコピーする。コピーは、パスワードマネージャーの添付や暗号化したUSBメモリなど、自分だけが読める場所へ移し、手元の余分なコピーは消す。GitやチャットやクラウドのPublicな場所には置かない。

バックアップが正しいかは、公開鍵を比べて確かめる。次のコマンドは、ファイルがあれば公開鍵を表示するだけで、書き換えない。**ファイルがない場合は新しい鍵を作る**ので、場所を間違えないようにする。

```sh
./fws keygen -out identity.key
```

Dockerの場合は、手元のファイルを読み取り専用で渡して確かめる。この方法では、ファイルがなくても新しい鍵は作られず、エラーになる（同じ名前の空のフォルダができたら消す）。

```sh
docker compose run --rm --no-deps --user root --cap-add DAC_OVERRIDE -v ./identity.key:/check.key:ro fws fws keygen -out /check.key
```

表示された値が、`fws status`の`peer_id`と同じならよい。

戻すときは、fwsdを止め、`key_path`の場所に置いてから起動する。Dockerでは、所有者もコンテナの利用者に合わせる。

```sh
docker compose stop fws
docker compose cp ./identity.key fws:/data/identity.key
docker compose run --rm --no-deps --user root --cap-add CHOWN --cap-add FOWNER --cap-add DAC_OVERRIDE fws sh -c 'chown 10001:10001 /data/identity.key && chmod 600 /data/identity.key'
docker compose up -d
```

索引は鍵のバックアップに含まれない。投入した元のJSONLを残しておけば、作り直せる。

### 公開ピアの鍵

接続する人は、公開ピアの公開鍵を設定に書いている。鍵が変わると全員が接続できなくなり、設定を書き換えてもらう必要がある。漏れた場合も新しい鍵に替えるしかないので、新しい公開鍵を、これまで案内していた場所で知らせる。

## 4. 自分のデータを提供する

自分の索引を、他の参加者の検索対象にできる。URLと題名を、1行に1件のJSONLで用意する。

```json
{"url":"https://example.com/post","title":"記事の題名","lang":"ja"}
```

[画面](web-ui.md)の設定で提供を始めるか、設定の`serve`を`true`にして起動し直し、投入する。画面で一度変えた後は、画面の設定が優先される。

```sh
docker compose up -d --force-recreate
docker compose exec -T fws fws ingest -live -config /etc/fws/config.yaml -file - < records.jsonl
```

Windows PowerShellでは`<`が使えないため、先に`docker compose cp records.jsonl fws:/data/records.jsonl`でコピーし、`-file /data/records.jsonl`とする。

- 分類を付ける場合は、[カテゴリの一覧](categories.md)から選び、`"categories":[{"path":"/Technology/AI","p":1}]`のように加える。
- 入れる前に、[配る内容と削除の基準](content-policy.md)を読む。
- `serve: true`にすると、他の人の検索語が自分のピアに届く。検索以外の目的で集めたり、公開したりしない。
- 新しく参加したピアには、しばらく一部の検索だけが届く。24時間以上つなぎ、応答の実績ができると、通常の扱いになる。
- 稼働中の更新と削除は[運用](operations.md#稼働中の索引の更新)を参照。

## 5. 更新する

[変更履歴](../CHANGELOG.md)を先に見る。通信仕様の版が変わる更新では、古い版のピアは接続できなくなる。

```sh
docker compose pull
docker compose up -d
```

`docker compose down -v`は、鍵と索引を消す。更新には使わない。

## 次に読むもの

- ClaudeなどのAIエージェントの検索手段にする：[MCPでつなぐ](mcp.md)、[AIエージェントから使う](agents.md)
- 自分のサイトのデータを集めて投入する：[Webクローラーで集める](crawl-and-ingest.md)
- 自分で中継（公開ピア）を置く：[VPSに置く](relay.md)、[証明書](tls-certificates.md)、[プロキシ公開](proxy.md)、[Northflank](northflank.md)
