# MCPでつなぐ

ClaudeなどのAIエージェントから、自分のピアを通して分散検索を使えるようにする手順。先に[はじめに](getting-started.md)の手順でピアを動かしておく。

**エージェントが作った検索語は、見知らぬ参加者のピアに平文で届く。** 先に[使う前に](agents.md#使う前に)を読む。

Claude Codeなどのプラグインに対応したエージェントでは、[プラグイン](plugins.md)で設定を省ける。

## つなぎ方を選ぶ

| | 同じPCのピアを使う | 別のPCのピアを使う |
|---|---|---|
| 仕組み | エージェントが`fws mcp`を起動する | ピアがHTTPで待ち受ける |
| エージェントのPCに要るもの | 稼働中のピア | なし。HTTPのMCPに直接つなげないアプリでは、Node.js 18以上 |
| ピアの設定の変更 | 要らない | 要る |
| 開くポート | なし | 1つ。合言葉が要る |

複数のPCから1台のピアを使う場合や、エージェントのPCに常駐物を置きたくない場合は、「別のPCのピアを使う」を選ぶ。

## 同じPCのピアを使う

エージェントの設定に、次のどちらかを加える。

実行ファイルでピアを動かしている場合。`command`は`fws`の絶対パスにする。Windowsでは`"C:\\fws\\fws.exe"`のように書く。

```json
{
  "mcpServers": {
    "fws": {"command": "/opt/fws/fws", "args": ["mcp"]}
  }
}
```

Dockerでピアを動かしている場合。`-f`は、使っている`compose.yaml`の絶対パスにする。`-T`を忘れると通信できない。

```json
{
  "mcpServers": {
    "fws": {
      "command": "docker",
      "args": ["compose", "-f", "/opt/flooding-web-search/deploy/quickstart/compose.yaml", "exec", "-T", "fws", "fws", "mcp"]
    }
  }
}
```

ピアの`api_listen`を変えた場合は、`mcp`の後に`-api http://127.0.0.1:18080`のように付ける。

設定ファイルの場所は[Claudeのデスクトップアプリ](#claudeのデスクトップアプリ)を参照。

## 別のPCのピアを使う

### 1. ピアで待ち受ける

**通信は暗号化されない。** 検索語と合言葉は、同じネットワークから読み取られうる。家庭内などの信頼できるLANだけで使い、ルーターでポートを開けない。

ピアの`config.yaml`に加える。

```yaml
mcp:
  listen: 0.0.0.0:8090
```

Dockerを使う場合は、`compose.yaml`と同じディレクトリに`compose.override.yaml`を作り、ポートを公開する。`192.0.2.10`は、ピアのPCのLANのIPアドレスに変える。

```yaml
services:
  fws:
    ports: ["192.0.2.10:8090:8090"]
```

設定を反映する。

```sh
docker compose up -d --force-recreate
docker compose logs fws
```

ログに「MCPの待ち受けを開始」と出ればよい。暗号化していないことの警告も出る。実行ファイルの場合は、`fwsd`を起動し直す。

### 2. 合言葉を確かめる

最初の起動時に、`key_path`と同じディレクトリの`mcp.token`に作られる。

```sh
docker compose exec fws cat /data/mcp.token
```

合言葉を知る人は、このピアを通して検索できる。チャットや公開の場所に貼らない。変えるには、ファイルを消してピアを再起動し、エージェントの設定も直す。

```sh
docker compose exec fws rm /data/mcp.token
docker compose restart fws
```

### 3. エージェントをつなぐ

以下の`192.0.2.10`はピアのPCのIPアドレスに、`合言葉`は2.で確かめた値に変える。

#### Claudeのデスクトップアプリ

アプリの「カスタムコネクタ」は[Anthropicのサーバーから接続する](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp)ため、LANのピアには届かない。代わりに[mcp-remote](https://github.com/geelen/mcp-remote)で中継する。アプリのPCに、Node.js 18以上を入れておく。

設定ファイルを開く。アプリのメニューの「Settings...」、「Developer」、「Edit Config」からも開ける。

| OS | 場所 |
|---|---|
| macOS | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Windows | `%APPDATA%\Claude\claude_desktop_config.json` |

`mcpServers`に`fws`を加える。ほかの項目がある場合は、消さずに並べる。

```json
{
  "mcpServers": {
    "fws": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "http://192.0.2.10:8090/mcp", "--transport", "http-only", "--allow-http", "--header", "Authorization:${AUTH_HEADER}"],
      "env": {"AUTH_HEADER": "Bearer 合言葉"}
    }
  }
}
```

- `Authorization:${AUTH_HEADER}`は、このまま書く。Windowsのアプリは、空白を含む引数を正しく渡せないことがある。空白のある値は`env`に置く。
- 保存したら、アプリを完全に終了して起動し直す。ウィンドウを閉じるだけでは反映されない。
- アプリの起動中は、`mcp-remote`の小さなプロセスが動く。

#### Claude Code

HTTPのMCPに直接つなげる。`mcp-remote`は要らない。

```sh
claude mcp add --transport http fws http://192.0.2.10:8090/mcp --header "Authorization: Bearer 合言葉"
claude mcp list
```

#### そのほかのエージェント

HTTP（Streamable HTTP）のMCPに対応していれば、次を設定する。対応していなければ、デスクトップアプリと同じように`mcp-remote`を使う。

| 項目 | 値 |
|---|---|
| URL | `http://192.0.2.10:8090/mcp` |
| ヘッダー | `Authorization: Bearer 合言葉` |

### インターネット越しに使う

ピアの待ち受けをそのまま公開しない。HTTPSを終端するプロキシを前に置き、ピアの`listen`は`127.0.0.1:8090`などにして、プロキシからだけ届くようにする。合言葉を知る人は、だれでもこのピアで検索できる。

## 確かめる

エージェントに「fwsで『ニュース』を検索して」と頼む。URL、題名、説明が返ればよい。使えるツールと結果の読み方は[AIエージェントから使う](agents.md)を参照。対応したエージェントには、使い方の[スキル](agents.md#スキル)も届く。

## うまくいかないとき

別のPCのピアを使う場合は、エージェントのPCから次を実行すると、どこで止まっているかが分かる。Windowsでは`curl.exe`とする。

```sh
curl -i -X POST http://192.0.2.10:8090/mcp
```

| 結果 | 意味と対応 |
|---|---|
| `401` | ピアには届いている。エージェントの設定の合言葉を確かめる。`Bearer`の後に空白が1つ要る |
| 接続できない | IPアドレス、Dockerのポートの公開、ピアのPCのファイアウォールを確かめる。ピアのログに「MCPの待ち受けを開始」があるかも見る |

| 症状 | 対応 |
|---|---|
| `mcp-remote`が認証のエラーになる、またはブラウザーを開こうとする | 合言葉が違う。ピアはブラウザーでの認証に対応していない |
| 「fwsdに接続できません」と返る | ピアが止まっている。`fws status`で確かめる |
| 検索できるが、0件が続く | `fws status`の`connections`が0なら、中継につながっていない。[確かめること](getting-started.md#確かめること)を参照 |
| アプリにツールが出ない | 設定ファイルのJSONの書き間違いと、`npx`を実行できるかを確かめ、アプリを完全に終了して起動し直す |
