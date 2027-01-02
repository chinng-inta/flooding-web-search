package strictjson

import "testing"

func TestObjectAcceptsExactlyOne(t *testing.T) {
	type settings struct {
		Words []string `json:"words"`
	}
	for raw, ok := range map[string]bool{
		`{}`: true, " \r\n{\"words\":[\"a\"]}\n ": true,
		``: false, `null`: false, ` null `: false, `[]`: false, `"a"`: false, `{`: false, `{"words":["a"]`: false,
		`{}{}`: false, `{} null`: false, `{"words":["a"]} x`: false, `{}}`: false, `{"word":[]}`: false,
	} {
		var s settings
		if e := Object([]byte(raw), &s); (e == nil) != ok {
			t.Errorf("%q: %v", raw, e)
		}
	}
}
