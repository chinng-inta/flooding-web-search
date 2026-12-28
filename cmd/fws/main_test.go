package main

import (
	"encoding/json"
	_ "github.com/chinng-inta/flooding-web-search/internal/dictionary/testdict"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchOnlyOverridesExplicitFlags(t *testing.T) {
	var got url.Values
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.URL.Query(); w.Write([]byte("{}")) }))
	defer s.Close()
	if e := run([]string{"search", "-api", s.URL, "-q", "search"}); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"top_k", "hops_remaining", "timeout"} {
		if got.Has(key) {
			t.Fatalf("implicit override: %v", got)
		}
	}
	if e := run([]string{"search", "-api", s.URL, "-q", "search", "-hops", "0", "-top-k", "7", "-timeout", "200ms"}); e != nil {
		t.Fatal(e)
	}
	if got.Get("hops_remaining") != "0" || got.Get("top_k") != "7" || got.Get("timeout") != "200ms" {
		t.Fatal(got)
	}
}

func TestInvalidIngestCreatesNoKeyOrIndex(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "identity.key")
	idx := filepath.Join(dir, "index")
	cfg := filepath.Join(dir, "config.yaml")
	input := filepath.Join(dir, "bad.jsonl")
	os.WriteFile(cfg, []byte("key_path: "+key+"\nindex_path: "+idx+"\n"), 0600)
	os.WriteFile(input, []byte("{\"url\":\"https://e.test/?x=%zz\"}\n"), 0600)
	if e := run([]string{"ingest", "-config", cfg, "-file", input}); e == nil {
		t.Fatal("invalid input accepted")
	}
	for _, p := range []string{key, idx} {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Fatalf("unexpected side effect: %s %v", p, e)
		}
	}
}

// -liveは設定ファイルの合言葉とAPIの場所を使い、索引や鍵には触れない。
func TestLiveCommandsUseTokenAndNeverOpenIndex(t *testing.T) {
	var got []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+strings.TrimSpace(string(b)))
		w.Write([]byte("{}"))
	}))
	defer s.Close()
	dir := t.TempDir()
	cfg, input := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "in.jsonl")
	line := `{"url":"https://e.test/a","title":"A"}`
	os.WriteFile(cfg, []byte("api_listen: "+strings.TrimPrefix(s.URL, "http://")+"\nkey_path: "+filepath.Join(dir, "identity.key")+"\nindex_path: "+filepath.Join(dir, "index")+"\n"), 0600)
	os.WriteFile(input, []byte(line+"\n"), 0600)
	ingest := []string{"ingest", "-live", "-config", cfg, "-file", input}
	if e := run(ingest); e == nil {
		t.Fatal("合言葉なしで依頼した")
	}
	os.WriteFile(filepath.Join(dir, "admin.token"), []byte("secret\n"), 0600)
	for _, args := range [][]string{ingest, {"delete", "-live", "-config", cfg, "-file", input}, {"delete", "-live", "-config", cfg, "-url", "https://e.test/b"}} {
		if e := run(args); e != nil {
			t.Fatal(args, e)
		}
	}
	want := []string{
		"POST /v1/admin/records Bearer secret " + line,
		`POST /v1/admin/records/delete Bearer secret {"urls":["https://e.test/a"]}`,
		`POST /v1/admin/records/delete Bearer secret {"urls":["https://e.test/b"]}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatal(strings.Join(got, "\n"))
	}
	for _, name := range []string{"identity.key", "index"} {
		if _, e := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(e) {
			t.Fatal("手元の索引か鍵に触れた", name)
		}
	}
	if e := run([]string{"delete", "-config", cfg, "-url", "https://e.test/b", "-file", input}); e == nil {
		t.Fatal("-fileと-urlの同時指定を受けた")
	}
}

func stdout(t *testing.T, args ...string) string {
	t.Helper()
	r, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	old := os.Stdout
	os.Stdout = w
	e = run(args)
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if e != nil {
		t.Fatal(e)
	}
	return string(out)
}

func TestIngestSkipsExcludedAndDeleteIgnoresList(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
	write := func(name, text string) {
		if e := os.WriteFile(path(name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	base := "key_path: " + path("identity.key") + "\nindex_path: " + path("index") + "\n"
	write("plain.yaml", base)
	write("config.yaml", base+"exclusion:\n  list_file: "+path("list.yaml")+"\n")
	write("in.jsonl", `{"url":"https://bad.test/1","title":"x"}`+"\n"+`{"url":"https://good.test/1","title":"x"}`+"\n"+`{"url":"https://bad.test/2","canonical_url":"https://good.test/2","title":"x"}`+"\n")
	write("list.yaml", "domains: [{domain: bad.test/}]\n")
	ingest := []string{"ingest", "-config", path("config.yaml"), "-file", path("in.jsonl")}
	if e := run(ingest); e == nil {
		t.Fatal("壊れた一覧で投入した")
	}
	for _, name := range []string{"identity.key", "index"} {
		if _, e := os.Stat(path(name)); !os.IsNotExist(e) {
			t.Fatalf("壊れた一覧で%sを作った", name)
		}
	}
	write("list.yaml", "domains: [{domain: bad.test}]\n")
	var got struct{ Records, Excluded int }
	if e := json.Unmarshal([]byte(stdout(t, ingest...)), &got); e != nil || got.Records != 1 || got.Excluded != 2 {
		t.Fatalf("%+v %v", got, e)
	}
	if out := stdout(t, "ingest", "-config", path("plain.yaml"), "-file", path("in.jsonl")); strings.Contains(out, "excluded") || !strings.Contains(out, `"records":3`) {
		t.Fatal("設定なしの出力が変わった", out)
	}
	write("list.yaml", "")
	stdout(t, "delete", "-config", path("config.yaml"), "-file", path("in.jsonl"))
}
