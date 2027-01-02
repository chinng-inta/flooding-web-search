# 配布の手順

タグをpushすると、GitHub Actionsが試験をやり直し、次の2つを作る。

| 配布物 | 場所 |
|---|---|
| 実行ファイル（Linux amd64・arm64、Windows amd64、macOS Intel・Apple Silicon）と`SHA256SUMS` | GitHubのReleaseの下書き |
| Dockerイメージ（linux/amd64、linux/arm64） | `ghcr.io/chinng-inta/flooding-web-search` |

## 手順

1. [変更履歴](../CHANGELOG.md)の「未公開」を、版と日付の見出しに変える。通信仕様や設定に互換性のない変更があれば、最初に書く。
2. `skills/`かプラグインの設定を変えた場合は、`scripts/build_plugins.py`の`VERSION`を上げて実行し、`plugins/`の変更もコミットする。
3. `main`でCIが成功していることを確かめる。
4. タグを付けてpushする。

   ```sh
   git tag v0.1.0
   git push origin v0.1.0
   ```

5. Releaseの下書きを確かめて、画面で公開する。
6. 初回だけ、GitHubのパッケージの設定で、イメージを公開（Public）に変える。初期状態では非公開で、他の人は取得できない。

Dockerイメージは、下書きの段階で`latest`にも反映される。

## 手元で作る

```sh
make dist VERSION=v0.1.0
```

`dist/`に、実行ファイルをまとめたファイルと`SHA256SUMS`ができる。Go、Python 3、sha256sumを使う。

実行ファイルに、WindowsとmacOSの開発元の署名は付けていない。初回の実行時にOSの警告が出ることがある。

## 版の付け方

`v0.1.0`の形式を使う。`v1.0.0`より前は、設定や通信仕様に互換性のない変更があれば2つ目の数字を、それ以外は3つ目の数字を上げる。通信仕様の版（現在3.0）とは別の番号である。
