package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/api"
)

// 初期データから消した文書は、再起動しても戻らない。
func TestDeletedSeedStaysDeletedAfterRestart(t *testing.T) {
	seed := filepath.Join(t.TempDir(), "seed.jsonl")
	if e := os.WriteFile(seed, []byte(`{"url":"https://seed.test/a","title":"seedword"}`+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	d := start(t, fmt.Sprintf("seed_file: %q\n", seed))
	present := func() bool { _, body := d.get("/v1/search?q=seedword"); return strings.Contains(body, "seed.test/a") }
	if !present() {
		t.Fatal("初期データが入らない")
	}
	token, e := api.ReadToken(filepath.Join(d.dir, "admin.token"))
	if e != nil {
		t.Fatal(e)
	}
	r, _ := http.NewRequest("POST", "http://"+d.api+"/v1/admin/records/delete", strings.NewReader(`{"urls":["https://seed.test/a"]}`))
	r.Header.Set("Authorization", "Bearer "+token)
	res, e := http.DefaultClient.Do(r)
	if e != nil || res.StatusCode != 200 {
		t.Fatal(res, e)
	}
	res.Body.Close()
	d.stop()
	d.wait(t)

	ctx, cancel := context.WithCancel(context.Background())
	d.stop = cancel
	defer cancel()
	go func() { d.done <- run(ctx, d.config) }()
	for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if code, _ := d.get("/readyz"); code == 200 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("準備完了にならない")
		}
	}
	if present() {
		t.Error("削除した初期データが戻った")
	}
	d.stop()
	d.wait(t)
}

func TestRefusesTokenOverKey(t *testing.T) {
	dir := t.TempDir()
	key, path := filepath.Join(dir, "identity.key"), filepath.Join(dir, "config.yaml")
	if e := os.WriteFile(path, []byte(fmt.Sprintf("api_listen: %q\nkey_path: %q\nindex_path: %q\nadmin:\n  token_file: %q\n", freeAddress(t), key, filepath.Join(dir, "index"), key)), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if e := run(ctx, path); e == nil {
		t.Fatal("鍵を上書きする設定で起動した")
	}
	if _, e := os.Stat(key); !os.IsNotExist(e) {
		t.Fatal("確認の前に鍵を作った", e)
	}
}
