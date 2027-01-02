// Package strictjsonは、保存した設定のJSONを、壊れていないことを確かめながら読む。
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Objectは、rawがJSONのオブジェクト1つだけのときに限り、vへ読み込む。
// nullや、後ろに残った別の内容を見過ごすと、壊れたファイルを「設定なし」として使ってしまう。
func Object(raw []byte, v any) error {
	if !bytes.HasPrefix(bytes.TrimLeft(raw, " \t\r\n"), []byte("{")) {
		return errors.New("JSONのオブジェクトではありません")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	if _, e := d.Token(); !errors.Is(e, io.EOF) {
		return errors.New("設定の後ろに、余分な内容があります")
	}
	return nil
}
