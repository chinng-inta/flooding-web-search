package webui

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
	"github.com/chinng-inta/flooding-web-search/internal/relays"
)

func asset(t *testing.T, name string) string {
	t.Helper()
	b, e := static.ReadFile("static/" + name)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func words(t *testing.T, language string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if e := json.Unmarshal([]byte(asset(t, "i18n/"+language+".json")), &out); e != nil {
		t.Fatal(language, e)
	}
	return out
}

// すべての表示言語が、同じ項目と同じ差し込みを持つ。
func TestLanguagesAreComplete(t *testing.T) {
	slots := regexp.MustCompile(`\{\w+\}`)
	sorted := func(s string) []string { v := slots.FindAllString(s, -1); slices.Sort(v); return v }
	english := words(t, "en")
	files, e := static.ReadDir("static/i18n")
	if e != nil || len(files) != len(Languages) {
		t.Fatal(len(files), e)
	}
	picker := asset(t, "i18n.js")
	for _, language := range Languages {
		if !strings.Contains(picker, language+": '") && !strings.Contains(picker, "'"+language+"': '") {
			t.Error("選択肢にない", language)
		}
		got := words(t, language)
		if len(got) != len(english) {
			t.Error(language, len(got), len(english))
		}
		for k, v := range english {
			if got[k] == "" || !slices.Equal(sorted(v), sorted(got[k])) {
				t.Errorf("%s %s: %q", language, k, got[k])
			}
		}
	}
}

// 画面とサーバーが使う項目が、すべて文言にある。
func TestEveryMessageHasWords(t *testing.T) {
	english := words(t, "en")
	need := []string{}
	script := asset(t, "app.js")
	for _, m := range regexp.MustCompile(`'((?:tab|common|closed|links|relay|add|reset|reason|search|kind|guard|language|serve|about|crawl|classify|key|pending|import|skip|error)\.[\w.]+)'`).FindAllStringSubmatch(script, -1) {
		need = append(need, m[1])
	}
	if len(need) < 100 {
		t.Fatal("項目を読み取れていない", len(need))
	}
	for _, r := range relays.All() {
		need = append(need, "relay."+r.ID, "relay."+r.ID+".note")
	}
	need = append(need, "kind.word")
	for _, p := range queryguard.Patterns {
		need = append(need, "kind."+p.Kind)
	}
	for _, s := range []string{"ok", "failed", "stopped", "interrupted"} {
		need = append(need, "crawl.result."+s)
	}
	for _, name := range []string{"peer_invalid", "peer_duplicate", "save_failed", "link_expired", "session_expired", "too_large", "invalid_request", "query_blocked", "busy", "shutting_down", "invalid_query", "confirm_serve", "guard_invalid", "settings_changed", "crawl_running", "crawl_not_set", "crawl_pending_full", "crawl_foreign", "crawl_no_key", "crawl_changed", "crawl_public", "crawl_provider", "key_invalid", "crawl_failed", "key_failed", "import_invalid", "public_peer", "offline", "unknown"} {
		need = append(need, "error."+name)
	}
	for _, k := range need {
		if english[k] == "" {
			t.Error("文言がない", k)
		}
	}
}

// 受け取った文字をHTMLやコードとして扱う書き方を、画面に入れない。
func TestScriptsNeverBuildHTML(t *testing.T) {
	for _, name := range []string{"app.js", "dom.js", "api.js", "i18n.js", "index.html"} {
		text := asset(t, name)
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "onclick=", "document.cookie", "localStorage"} {
			if strings.Contains(text, bad) {
				t.Error(name, bad)
			}
		}
	}
}
