package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/chinng-inta/flooding-web-search/internal/config"
	"github.com/chinng-inta/flooding-web-search/internal/queryguard"
)

const protectUsage = "使い方: fws protect list|add|remove|allow|deny|found|check [-config 設定ファイル]"

// protectは、稼働中のfwsdの「守る語」を見たり、変えたりする。
// 語は標準入力からも渡せる。引数に書くと、シェルの履歴に残るため。
func protect(f *flag.FlagSet, args []string) error {
	if len(args) == 0 {
		return errors.New(protectUsage)
	}
	action := args[0]
	cfg := f.String("config", "config.yaml", "設定ファイル")
	var text, replace *string
	switch action {
	case "list":
	case "add":
		text = f.String("word", "", "守る語。-なら標準入力から読む")
		replace = f.String("replace", "", "代わりに送る語。空にすると、取り除いて送る。指定しなければ、検索を止める")
	case "remove":
		text = f.String("word", "", "外す語。-なら標準入力から読む")
	case "allow", "deny":
		text = f.String("kind", "", "書式から見分ける種類。種類はfws protect listで分かる")
	case "found":
		text = f.String("set", "", "書式で見つけたときの動き。remove（取り除いて検索）かstop（検索を止める）")
	case "check":
		text = f.String("q", "", "送らずに調べる検索語。-なら標準入力から読む")
	default:
		return errors.New(protectUsage)
	}
	if e := f.Parse(args[1:]); e != nil {
		return e
	}
	if f.NArg() > 0 {
		return errors.New(protectUsage)
	}
	c, e := config.Load(*cfg)
	if e != nil {
		return e
	}
	value := ""
	if text != nil {
		if value = *text; value == "-" {
			raw, e := io.ReadAll(io.LimitReader(os.Stdin, config.MaxQueryTextBytes+1))
			if e != nil {
				return e
			}
			value = string(raw)
		}
		if value = strings.TrimSpace(value); value == "" {
			return fmt.Errorf("対象の語か種類か動きが空です")
		}
	}
	const path = "/v1/admin/query-guard"
	if action == "check" {
		raw, _ := json.Marshal(map[string]string{"query": value})
		return admin(c, path+"/check", "application/json", raw)
	}
	// 画面などがほかで変えた直後なら、新しい内容に、もう一度変更を加える。
	var seen *seenWord
	for range 5 {
		if stale, err := change(c, path, action, value, replace, f, &seen); !stale {
			return err
		} else {
			e = err
		}
	}
	return e
}

// seenWordは、最初に読んだときの、対象の語の登録。登録がなければwordはゼロ値。
type seenWord struct{ word queryguard.Word }

// changeは、今の内容を読み、1つの変更を加えて戻す。staleは、その間にほかで変わったこと。
// 対象の語の登録がseenから変わっていれば、ほかで強めた設定を消さないよう、変えずに終える。
func change(c config.Config, path, action, value string, replace *string, f *flag.FlagSet, seen **seenWord) (stale bool, e error) {
	res, e := adminDo(c, http.MethodGet, path, "", nil)
	if e != nil {
		return false, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false, show(res, nil)
	}
	var s queryguard.Revised
	if e = json.NewDecoder(res.Body).Decode(&s); e != nil {
		return false, e
	}
	if action == "add" || action == "remove" {
		var now seenWord
		if i := slices.IndexFunc(s.Words, func(w queryguard.Word) bool { return w.Word == value }); i >= 0 {
			now.word = s.Words[i]
		}
		if *seen == nil {
			*seen = &now
		} else if **seen != now {
			return false, errors.New("その語の登録が、ほかで変わりました。fws protect listで確かめて、もう一度実行してください")
		}
	}
	switch action {
	case "list":
		kinds := map[string]bool{}
		for _, p := range queryguard.Patterns {
			kinds[p.Kind] = !slices.Contains(s.Allow, p.Kind)
		}
		return false, json.NewEncoder(os.Stdout).Encode(map[string]any{"words": s.Words, "kinds": kinds, "found": map[bool]string{false: "remove", true: "stop"}[s.Stop]})
	case "add":
		w := queryguard.Word{Word: value, Action: queryguard.ActionBlock}
		f.Visit(func(x *flag.Flag) {
			if x.Name == "replace" {
				w.Action, w.Replace = queryguard.ActionReplace, *replace
			}
		})
		s.Words = append(slices.DeleteFunc(s.Words, func(o queryguard.Word) bool { return o.Word == value }), w)
	case "remove":
		n := len(s.Words)
		if s.Words = slices.DeleteFunc(s.Words, func(o queryguard.Word) bool { return o.Word == value }); len(s.Words) == n {
			return false, fmt.Errorf("その語は登録されていません")
		}
	case "found":
		if value != "remove" && value != "stop" {
			return false, fmt.Errorf("-setはremoveかstopです")
		}
		s.Stop = value == "stop"
	case "allow":
		s.Allow = append(s.Allow, value)
	case "deny":
		s.Allow = slices.DeleteFunc(s.Allow, func(k string) bool { return k == value })
	}
	raw, e := json.Marshal(s)
	if e != nil {
		return false, e
	}
	res, e = adminDo(c, http.MethodPut, path, "application/json", raw)
	if e != nil || res.StatusCode != http.StatusOK {
		return e == nil && res.StatusCode == http.StatusConflict, show(res, e)
	}
	// 応答には守る語の一覧が入る。端末や自動実行の記録に残さないよう、一覧はlistだけが出す。
	defer res.Body.Close()
	_, e = fmt.Println(`{"saved":true}`)
	return false, e
}
