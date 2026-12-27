package exclusion

import "testing"

// 配布する見本が、そのまま読めることを確かめる。
func TestExampleFile(t *testing.T) {
	l, e := Open("../../deploy/exclusion.example.yaml")
	if e != nil {
		t.Fatal(e)
	}
	if !l.Excludes("http://example.com/private/page/", "") || !l.Excludes("https://www.example.net/", "") || l.Excludes("https://example.com/", "") {
		t.Fatal("見本の内容と判定が合わない")
	}
}
