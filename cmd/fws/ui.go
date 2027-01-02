package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// uiは、画面を1回だけ開けるリンクを、稼働中のfwsdからもらって表示する。
func ui(f *flag.FlagSet, args []string) error {
	cfg := f.String("config", "config.yaml", "設定ファイル")
	if e := f.Parse(args); e != nil {
		return e
	}
	c, e := config.Load(*cfg)
	if e != nil {
		return e
	}
	link, e := uiLink(c, *cfg)
	if e != nil {
		return e
	}
	linkNotice()
	fmt.Println(link)
	return nil
}

func linkNotice() {
	minutes := int(config.UILinkTimeout.Minutes())
	fmt.Fprintf(os.Stderr, "このPCのブラウザーで、%d分以内に開いてください。使えるのは1回だけです。\nOpen this link in a browser on this PC within %d minutes. It works once.\n", minutes, minutes)
}

// uiLinkは、稼働中のfwsdに、画面を1回だけ開けるリンクを作らせる。
func uiLink(c config.Config, path string) (string, error) {
	if c.UI.Listen == "" {
		return "", fmt.Errorf("画面は無効です。%sに次の2行を足し、fwsdを起動し直してください:\nui:\n  listen: 127.0.0.1:8081", path)
	}
	res, e := adminDo(c, http.MethodPost, "/v1/admin/ui-link", "", nil)
	if e != nil {
		return "", e
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("稼働中のfwsdで画面が有効になっていません。fwsdを起動し直してください")
	}
	if res.StatusCode != http.StatusOK {
		return "", show(res, nil)
	}
	var out struct {
		URL string `json:"url"`
	}
	if e = json.NewDecoder(res.Body).Decode(&out); e != nil {
		return "", e
	}
	return out.URL, nil
}
