package urlnorm

import "testing"

func TestPortsAreComparedAsNumbers(t *testing.T) {
	for raw, want := range map[string]string{
		"https://e.test:0443/a": "https://e.test/a", "http://e.test:00080/a": "http://e.test/a",
		"https://e.test:/a": "https://e.test/a", "https://e.test:08443/a": "https://e.test:8443/a",
		"https://e.test:80/a": "https://e.test:80/a", "https://[2001:db8::1]:0443/a": "https://[2001:db8::1]/a",
	} {
		if got, e := Normalize(raw); e != nil || got != want {
			t.Errorf("%s: %s %v", raw, got, e)
		}
	}
	for _, raw := range []string{"https://e.test:65536/", "https://e.test:99999999999999999999/"} {
		if got, e := Normalize(raw); e == nil {
			t.Errorf("範囲外のポートを受け入れた: %s %s", raw, got)
		}
	}
}

// ブラウザと同じく、パスの\だけを/とみなす。
func TestBackslashInPathIsSlash(t *testing.T) {
	for raw, want := range map[string]string{
		`https://e.test/a\b`: "https://e.test/a/b", `https://e.test/a\..\b\`: "https://e.test/b",
		`https://e.test/a%5Cb`:   "https://e.test/a%5Cb",
		`https://e.test/a?q=x\y`: `https://e.test/a?q=x%5Cy`, `https://e.test/a#x\y`: "https://e.test/a",
	} {
		got, e := Normalize(raw)
		if e != nil || got != want {
			t.Errorf("%s: %s %v", raw, got, e)
		}
		if again, e := Normalize(got); e != nil || again != got {
			t.Errorf("繰り返すと変わる: %s %s %v", got, again, e)
		}
	}
	if got, e := Normalize(`https://e.test\@other.test/`); e == nil {
		t.Error("ホスト部の\\を受け入れた", got)
	}
}

func TestIDNARunsBeforeLowercasing(t *testing.T) {
	for raw, want := range map[string]string{
		"https://wİki.test/": "https://xn--wiki-rwc.test/", "https://WIKI.test/": "https://wiki.test/",
		"https://例え.テスト/": "https://xn--r8jz45g.xn--zckzah/", "https://BÜCHER.test/": "https://xn--bcher-kva.test/",
	} {
		if got, e := Normalize(raw); e != nil || got != want {
			t.Errorf("%s: %s %v", raw, got, e)
		}
	}
}
