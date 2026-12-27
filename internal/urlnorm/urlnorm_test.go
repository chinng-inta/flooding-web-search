package urlnorm

import "testing"

func TestNormalizeAndIdempotence(t *testing.T) {
	cases := map[string]string{
		"https://例え.テスト/a":                                             "https://xn--r8jz45g.xn--zckzah/a",
		"HTTPS://Example.COM:443/a/../%7euser/?utm_source=x&b=2&a=1#f": "https://example.com/~user?a=1&b=2",
		"https://e.test/a%2fb":                                         "https://e.test/a%2Fb",
		"https://e.test/?value=a;b":                                    "https://e.test/?value=a;b",
		"https://e.test/?flag&flag=":                                   "https://e.test/?flag&flag=",
		"http://[::1]:80/a":                                            "http://[::1]/a",
	}
	for in, want := range cases {
		got, e := Normalize(in)
		if e != nil || got != want {
			t.Fatalf("%s => %s %v; want %s", in, got, e, want)
		}
		again, e := Normalize(got)
		if e != nil || again != got {
			t.Fatalf("not idempotent: %s", got)
		}
	}
	for _, in := range []string{"https://e.test/?x=%zz", "https://e.test/%zz", "https://user:secret@e.test/a", "ftp://e.test/a"} {
		if _, e := Normalize(in); e == nil {
			t.Fatalf("accepted %s", in)
		}
	}
}
