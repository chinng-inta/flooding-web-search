// Package testdictは、試験で通信せずに済むよう、Goモジュールに入っている同じ版の辞書を使う。
// 配布物に辞書を入れないため、試験以外から読み込まない。
package testdict

import (
	"github.com/chinng-inta/flooding-web-search/internal/dictionary"
	"github.com/ikawaha/kagome-dict/ipa"
)

func init() { dictionary.Use(ipa.Dict()) }
