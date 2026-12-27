package urlnorm

import (
	"strings"
	"testing"
)

func TestInvalidHostsAndValidASCIIIPHosts(t *testing.T) {
	for _, host := range []string{"a..b", ".", "-x.com", "x-.com", strings.Repeat("a", 64) + ".com", `a<b>".com`, strings.Repeat("abc.", 64) + "test"} {
		if got, e := Normalize("https://" + host + "/a"); e == nil {
			t.Fatalf("invalid host %q accepted as %q", host, got)
		}
	}
	for _, host := range []string{"my_site.example.com", "r3---sn-xxx.googlevideo.com", "localhost", "127.0.0.1", "[2001:db8::1]"} {
		if _, e := Normalize("https://" + host + "/a"); e != nil {
			t.Fatalf("valid host %q: %v", host, e)
		}
	}
}
func TestEmptyQueriesDotHostsAndEscapedUnsafeASCII(t *testing.T) {
	for _, raw := range []string{"https://example.com/a?", "https://example.com/a?&", "https://example.com/a?utm_source=x", "https://example.com./a"} {
		if got, e := Normalize(raw); e != nil || got != "https://example.com/a" {
			t.Fatalf("%s: %s %v", raw, got, e)
		}
	}
	raw, e := Normalize("https://e.test/a?q=\"<> {}|")
	escaped, f := Normalize("https://e.test/a?q=%22%3C%3E%20%7B%7D%7C")
	if e != nil || f != nil || raw != escaped {
		t.Fatalf("unsafe ASCII differs: %s %s %v %v", raw, escaped, e, f)
	}
	again, e := Normalize(raw)
	if e != nil || again != raw {
		t.Fatal("not idempotent", again, e)
	}
}
