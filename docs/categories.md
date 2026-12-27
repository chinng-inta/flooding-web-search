# カテゴリの一覧

索引に付けるカテゴリの共通の一覧。正本は[taxonomy/categories.json](../taxonomy/categories.json)で、版は`1`。このプロジェクトで作ったもので、外部の分類の文章やデータは写していない。

第1階層は18、第2階層までとする。検索では`/Technology`のように指定すると、その下もすべて対象になる。大文字と小文字は区別する。

| 第1階層 | 内容 | 第2階層 |
|---|---|---|
| `/Technology` | 情報技術、機器 | `AI`, `Programming`, `Mobile`, `Gadget`, `Web` |
| `/Security` | 情報セキュリティ | `Library`, `OS`, `App`, `Incident` |
| `/Government` | 官公庁の文書。下位は国・地域の符号 | `JP`, `US`, `EU` |
| `/Business` | 経済、企業 | `Economy`, `Finance`, `RealEstate`, `Energy` |
| `/Politics` | 政治 | `Elections`, `Diplomacy` |
| `/World` | 国・地域の話題 | `Asia`, `Europe`, `MiddleEast`, `Americas`, `Africa`, `Oceania` |
| `/Society` | 社会 | `Crime`, `Local` |
| `/Disaster` | 災害、防災 | `Weather`, `Earthquake` |
| `/Science` | 科学 | `Space`, `Environment` |
| `/Health` | 健康 | `Medical`, `PublicHealth` |
| `/Life` | 暮らし、趣味 | `Travel`, `Food`, `Culture` |
| `/Entertainment` | 娯楽、芸能 | `Game`, `Music`, `Movie`, `Anime`, `TV` |
| `/Sports` | スポーツ | `Baseball`, `Soccer`, `Motorsport` |
| `/Reference` | 調べもの | `Education`, `Dictionary` |
| `/Shopping` | 通販、商品 | なし |
| `/Home` | 住まい、家事、園芸 | なし |
| `/Arts` | 美術、文学、写真 | なし |
| `/News` | ニュース記事。話題の分類と併せて付ける | なし |

## 付け方

- 合うものを1件以上付ける。複数付けてよい。合うものがなければ付けない。
- 第2階層に合うものがあれば`/Technology/AI`のように付ける。上の`/Technology`を重ねて付けなくても、`/Technology`の検索で見つかる。
- ニュース記事には`/News`と、話題のカテゴリを付ける。
- 趣味やレジャーは`/Life`、ゲームは`/Entertainment/Game`、地域や国の話題は`/World`に入れる。
- `/Government`の第2階層は、ISO 3166-1の2文字の国コードか`EU`とする。国を増やすときは一覧に足す。
- レコードの`classifier.taxonomy_version`に、使った一覧の版を入れる。

## 一覧にない名前

ピアは一覧にない名前も受け付け、拒否しない。形式の条件（`/`で始まる、512バイト以下、1件50個まで）だけを確かめる。一覧にない名前を使うと、一覧から選んで検索する人には見つからない。

## 変更するとき

ワイヤの版は変わらない。`taxonomy_version`は検索結果では送らない。

- 追加はいつでもよい。古い版のピアともそのまま検索できる。
- 名前の変更と削除は避ける。すでに投入したデータと、ほかのピアの索引には古い名前が残り、新しい名前では見つからない。
- 変えたら`version`を1つ上げ、この表も直す。`python scripts/test_categories.py`が、表と正本の一致を確かめる。
