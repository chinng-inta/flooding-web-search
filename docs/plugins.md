# プラグインで導入する

MCPのつなぎ方と、検索語の選び方を教える[スキル](agents.md#スキル)を、まとめてAIエージェントに入れる。先に[はじめに](getting-started.md)の手順でピアを動かし、[使う前に](agents.md#使う前に)を読んでおく。

プラグインに、実行ファイルとピアは含まれない。索引、鍵、管理用の合言葉にも触れない。

## 選び方

| プラグイン | 使う場面 | 必要なもの |
|---|---|---|
| `flooding-web-search` | 同じPCで、実行ファイルのピアを動かしている | `fws`コマンドに`PATH`が通っていること |
| `flooding-web-search-docker` | 同じPCで、`deploy/quickstart`のDockerの構成を動かしている | `docker`コマンド |
| `flooding-web-search-remote` | 別のPCのピアを使う | [ピアの待ち受け](mcp.md#1-ピアで待ち受ける)と合言葉。Claude Codeだけで使える |

入れるのは1つだけにする。すでに`fws`をMCPとして登録している場合は、先に外す。両方あると、同じツールが二重に出る。

## Claude Code

```sh
claude plugin marketplace add chinng-inta/flooding-web-search
claude plugin install flooding-web-search@flooding-web-search
```

対話の画面では、`/plugin`からも導入できる。Dockerの場合は、2行目を`flooding-web-search-docker@flooding-web-search`にする。

別のPCのピアを使う場合は、導入した後に、対話の画面でURLと合言葉を入れる。コマンドの引数に合言葉を書くと、シェルの履歴に残る。

```text
/plugin install flooding-web-search-remote@flooding-web-search
/plugin configure flooding-web-search-remote@flooding-web-search
```

合言葉は、設定ファイルではなく、Claude Codeの認証情報の保存場所に入る。通信は暗号化されないので、信頼できるLANだけで使う。

更新と削除は次のとおり。

```sh
claude plugin marketplace update flooding-web-search
claude plugin update flooding-web-search@flooding-web-search
claude plugin uninstall flooding-web-search@flooding-web-search
```

## そのほかのエージェント

`plugins/`の中の`flooding-web-search`と`flooding-web-search-docker`は、[Agent Plugins 1.0](https://agent-plugins.org/)の形式にも沿っている。この形式に対応したエージェントには、ディレクトリごと渡す。導入の方法はエージェントごとに違う。

対応していないエージェントでは、[MCPでつなぐ](mcp.md)と[スキルのコピー](agents.md#コピーして使う)を使う。

## 確かめる

エージェントに「fwsで『ニュース』を検索して」と頼む。つながらない場合は、次を確かめる。

| 症状 | 対応 |
|---|---|
| `fws`が見つからない | エージェントを起動した環境で`fws version`が動くかを確かめる。`PATH`を変えたら、エージェントを起動し直す |
| Dockerのコンテナが見つからない | `docker ps`で名前を確かめる。プラグインは`fws-fws-1`につなぐ。プロジェクト名を変えている場合は、[MCPの設定](mcp.md#同じpcのピアを使う)を手で書く |
| 「fwsdに接続できません」と返る | ピアが止まっているか、`api_listen`を変えている。変えている場合は、MCPの設定を手で書く |
