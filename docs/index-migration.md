# 索引の版を更新する

現在の索引版は`fws-index/3-urlnorm/3-kagome/2`。URLの検証・重複排除キーを更新したため、無印・旧版をそのまま開かない。無印には作成途中で停止した未初期化索引も含む。起動時に自動削除・書換えはしない。

この版のうち、カタカナの複合語を分けて入れる前（[ADR-0016](adr/0016-katakana-compounds.md)）に作った索引は、そのまま使える。途中の語でも見つかるようにするには、同じ`index_path`へ元のJSONLを投入し直す。

元のJSONLから新しいパスへ投入する。旧索引と`identity.key`を保持し、鍵を再生成しない。元データを追加して使っている環境は、以下のデモ用`/seed.jsonl`を自分の元JSONLへ置き換える。

## Composeの既存volumeを保持する

リポジトリのルートで実行する。まずデーモンを停止する。

```powershell
docker compose -p fws-mvp -f deploy/compose/compose.yaml stop
docker compose -p fws-mvp -f deploy/compose/compose.yaml build
```

`deploy/compose/p.yaml`、`q.yaml`、`a.yaml`、`b.yaml`、`c.yaml`、`c-private.yaml`の`index_path`だけを、既存パスと異なる未使用パスへ変更する。同梱設定は既定で以下のv3パスになっている。このパスにも旧版や別用途の索引がある場合は、さらに未使用のパスへ変更する。`key_path`とvolume名は維持する。

```yaml
index_path: /data/index-v3
key_path: /data/identity.key
```

各停止中ノードのvolumeに新しい索引を作る。

```powershell
foreach ($nodeName in @('p', 'q', 'a', 'b', 'c')) {
    docker compose -p fws-mvp -f deploy/compose/compose.yaml run --rm --no-deps $nodeName fws ingest -config "/etc/fws/$nodeName.yaml" -file /seed.jsonl
    if ($LASTEXITCODE -ne 0) { throw "$nodeName の再投入に失敗しました。起動前に設定と元JSONLを確認してください。" }
}
docker compose -p fws-mvp -f deploy/compose/compose.yaml up -d
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws status
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws search -q network-check
```

起動後はAのconnections=2、B/Cのconnections=1を確認する。`logs --tail 50`で索引の版拒否が無いことも確認する。旧`/data/index`はvolume内に残る。`down -v`は鍵と索引を含むvolumeを削除するため、この更新手順では使用しない。

失敗時は停止状態で原因を修正して再投入する。旧設定へ戻す場合、旧索引の版に対応した旧バイナリも必要になる。

## ローカル実行

daemonを停止し、設定のindex_pathを未使用の`data/index-v3`などへ変更する。key_pathはそのまま使い、`fws ingest -config config.yaml -file 元データ.jsonl`を実行してから再起動する。索引だけから元JSONL全体を復元する機能はMVPに含まれない。

## bash版（既存volumeを保持）

同じindex_path変更と元JSONL確認を先に行う。失敗時は起動せず、原因を直す。

```bash
set -e
docker compose -p fws-mvp -f deploy/compose/compose.yaml stop
docker compose -p fws-mvp -f deploy/compose/compose.yaml build
for node in p q a b c; do
  docker compose -p fws-mvp -f deploy/compose/compose.yaml run --rm --no-deps "$node" fws ingest -config "/etc/fws/$node.yaml" -file /seed.jsonl
done
docker compose -p fws-mvp -f deploy/compose/compose.yaml up -d
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws status
docker compose -p fws-mvp -f deploy/compose/compose.yaml exec a fws search -q network-check
```

使い捨てデモに限り`docker compose -p fws-mvp -f deploy/compose/compose.yaml down -v`で初期化できる。鍵を含む全volumeが削除され、peer_idとpinも変わる。保存データがある環境では上記の保持手順を使う。
