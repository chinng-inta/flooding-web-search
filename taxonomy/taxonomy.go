// Package taxonomyは、分類の一覧の正本（categories.json）をプログラムから使えるようにする。
package taxonomy

import (
	_ "embed"
	"encoding/json"
	"maps"
	"slices"
)

//go:embed categories.json
var raw []byte

// Taxonomyは分類の一覧。Categoriesは、パスから説明を引く。
type Taxonomy struct {
	Version    string            `json:"version"`
	Categories map[string]string `json:"categories"`
}

// Loadは一覧を返す。ファイルはビルド時に埋め込まれ、テストで検査している。
func Load() Taxonomy {
	var t Taxonomy
	if e := json.Unmarshal(raw, &t); e != nil {
		panic(e)
	}
	return t
}

// Pathsはパスを名前の順に返す。
func (t Taxonomy) Paths() []string {
	return slices.Sorted(maps.Keys(t.Categories))
}
