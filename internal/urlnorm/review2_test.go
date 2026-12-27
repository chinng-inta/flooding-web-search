package urlnorm

import "testing"

func TestASCIIHostsRawQueriesAndEmptyDelimiter(t *testing.T) {
	for _, host := range []string{"my_site.example.com", "r3---sn-xxx.googlevideo.com"} {
		got, e := Normalize("https://" + host + "/a")
		if e != nil || got != "https://"+host+"/a" {
			t.Fatalf("%s: %s %v", host, got, e)
		}
	}
	for _, pair := range [][2]string{
		{"https://e.test/a?q=日本", "https://e.test/a?q=%E6%97%A5%E6%9C%AC"},
		{"https://e.test/a?q=a b", "https://e.test/a?q=a%20b"},
	} {
		a, e := Normalize(pair[0])
		b, f := Normalize(pair[1])
		if e != nil || f != nil || a != b {
			t.Fatalf("%q: %s %s %v %v", pair, a, b, e, f)
		}
	}
	a, _ := Normalize("https://e.test/a?")
	b, _ := Normalize("https://e.test/a")
	if a != b {
		t.Fatal("empty query must share the dedup key")
	}
}
