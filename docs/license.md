# ライセンスとソースコードの入手先

本ソフトウェアは[GNU AGPL v3](../LICENSE)（SPDX: `AGPL-3.0-only`）で配布する。著作権者はchinng-inta。ここは要点の説明で、正しい条件はLICENSEの本文にある。

| すること | 必要なこと |
|---|---|
| そのまま動かす、検索する | なし |
| 他の人へ配る | 同じライセンスで配り、ソースコードを入手できるようにする |
| 改造した公開ピアを、他の人に使わせる | その改造版のソースコードを、ネットワーク越しの利用者が入手できるように案内する（第13条） |

## 入手先の表示

`fws version`、`fws status -detail`の`version.source`、fwsdの起動ログに出る。通信仕様には載らないため、接続した相手には表示されない。

改造版を公開運用する人は、次の両方を行う。

1. ビルド時に、自分のソースコードの公開先を入れる。

   ```sh
   docker build --build-arg FWS_SOURCE_URL=https://example.com/your-fork -t fws:custom .
   ```

2. 公開ピアの接続先と公開鍵を案内しているページなど、利用者が必ず見る場所に同じURLを載せる。

## 使っている外部コード

配布するバイナリに入る外部コードのライセンス文は、[THIRD_PARTY_LICENSES.txt](../THIRD_PARTY_LICENSES.txt)にまとめた。Dockerイメージでは`/usr/share/doc/fws/`にある。Dockerイメージに含まれるDebianのパッケージの分は、`/usr/share/doc/<パッケージ名>/copyright`にある。

2026-12-28に、`cmd/`以下が実際に使うモジュールを確認した。

| 種類 | 例 | AGPL-3.0との両立 |
|---|---|---|
| Apache-2.0 | Bleve、Prometheus | 両立する（[FSFの一覧](https://www.gnu.org/licenses/license-list.html#apache2)ではGPLv3と両立） |
| MIT、BSD、ISC | Kagome（日本語の単語分割。辞書は含まない）、`golang.org/x/*`、coder/websocket | 両立する |

### 日本語の辞書は配布しない

日本語の検索に使う辞書（mecab-ipadic）は、ソースコードにも配布物にも入れていない。各ピアが最初の起動時に、[Kagomeの辞書の配布元](https://github.com/ikawaha/kagome-dict/tree/ipa/v1.2.6/ipa)から取得する。

辞書には、このソフトウェアとは別の、NAISTとICOTの条件（SPDX: `NAIST-2003`）が適用される。使用・再配布・改変は認められているが、GPL系のライセンスとの両立を明言した公式の見解は見つかっていない。**取得した辞書を人に渡すときや、辞書を入れたDockerイメージなどを配るときは、[条件の原文](https://github.com/taku910/mecab/blob/master/mecab-ipadic/COPYING)を付ける。**

go.modにあるgo-faissは、配布するバイナリには入らない（`make build`で検査する）。

依存を変えたら作り直す。CIは、内容が依存と合わなければ失敗する。

```sh
python3 scripts/third_party_licenses.py
```
