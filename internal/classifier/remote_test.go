package classifier

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chinng-inta/flooding-web-search/internal/record"
	"github.com/chinng-inta/flooding-web-search/taxonomy"
)

func serve(t *testing.T, name string, c Config, h http.HandlerFunc) (*remote, *[]time.Duration) {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c.Provider = name
	cl, e := New(c, " secret-key\n")
	if e != nil {
		t.Fatal(e)
	}
	r, waits := cl.(*remote), &[]time.Duration{}
	r.endpoint = s.URL
	r.wait = func(_ context.Context, d time.Duration) error { *waits = append(*waits, d); return nil }
	return r, waits
}

// 応答の形は、各社の公式文書の例に合わせる。
const (
	namedReply  = `{"model":"m-1.2","answers":{"topic":{"type":"choice","choice":"/Technology/AI","probabilities":{"/Technology/AI":0.8,"other":0.2},"confidence":0.7},"news":{"type":"noul","noul":0.9},"harmful":{"type":"noul","noul":0.1},"useless":{"type":"noul","noul":0.1}},"usage":{"input_tokens":1}}`
	geminiReply = `{"answers":{"topic":{"type":"choice","choice":"/Technology/AI","probabilities":{"/Technology/AI":0.8,"other":0.2},"confidence":0.8},"news":{"type":"noul","noul":0.9,"confidence":0.9},"harmful":{"type":"noul","noul":0.5,"confidence":0.5},"useless":{"type":"noul","noul":0.7}},"usage":{"total_input_tokens":1}}`
	listedReply = `{"answers":[{"type":"choice","name":"topic","choice":"/Technology/AI","probabilities":[{"value":"/Technology/AI","probability":0.8},{"value":"other","probability":0.2}],"confidence":0.7},{"type":"predicate","name":"news","probability":0.9},{"type":"predicate","name":"harmful","probability":0.1},{"type":"predicate","name":"useless","probability":0.1}]}`
)

func TestProviders(t *testing.T) {
	topics := len(taxonomy.Load().Categories) // /Newsを除き、otherを加えた数
	if topics > 255 {
		t.Fatalf("選択肢の上限255を超えています: %d", topics)
	}
	for name, want := range map[string]struct{ reply, header, value, input, model string }{
		"jev":    {namedReply, "Authorization", "Bearer secret-key", "state", "jev/m-1.2"},
		"gemini": {geminiReply, "x-goog-api-key", "secret-key", "input", "gemini/gemini-decision-2"},
		"openai": {listedReply, "Authorization", "Bearer secret-key", "input", "openai/gpt-6-luna"},
	} {
		t.Run(name, func(t *testing.T) {
			var got map[string]any
			r, _ := serve(t, name, Config{}, func(w http.ResponseWriter, q *http.Request) {
				if q.Method != "POST" || q.Header.Get(want.header) != want.value || q.Header.Get("Content-Type") != "application/json" {
					t.Error(q.Method, q.Header)
				}
				if e := json.NewDecoder(q.Body).Decode(&got); e != nil {
					t.Error(e)
				}
				io.WriteString(w, want.reply)
			})
			res, e := r.Classify(context.Background(), Input{URL: "https://e.test/", Title: "題名", Description: "説明", Text: "本文"})
			if e != nil {
				t.Fatal(e)
			}
			if c := []record.Category{{Path: "/Technology/AI", Probability: 0.8}, {Path: "/News", Probability: 0.9}}; !reflect.DeepEqual(res.Categories, c) {
				t.Error(res.Categories)
			}
			if res.Harmful != (name == "gemini") || res.Useless != (name == "gemini") {
				t.Error("有害の判定", res.Harmful)
			}
			if res.Classifier.Model != want.model || res.Classifier.TaxonomyVersion != taxonomy.Load().Version {
				t.Error(res.Classifier)
			}
			text, _ := got[want.input].(string)
			for _, s := range []string{"題名", "説明", "本文", "https://e.test/"} {
				if !strings.Contains(text, s) {
					t.Errorf("%qを送っていません: %s", s, text)
				}
			}
			options := 0
			if name == "openai" {
				options = len(got["questions"].([]any)[0].(map[string]any)["choices"].([]any))
			} else {
				options = len(got["questions"].(map[string]any)["topic"].(map[string]any)["criteria"].(map[string]any))
			}
			if options != topics {
				t.Errorf("選択肢の数: %d, want %d", options, topics)
			}
		})
	}
}

func TestChoose(t *testing.T) {
	r := &remote{threshold: 0.5}
	for name, c := range map[string]struct {
		in   answers
		want []record.Category
	}{
		"第1階層にまとめる": {answers{topics: map[string]float64{"/Technology/AI": 0.375, "/Technology/Security": 0.25, "other": 0.375}}, []record.Category{{Path: "/Technology", Probability: 0.625}}},
		"決めきれない":    {answers{topics: map[string]float64{"/Technology/AI": 0.3, "/Health": 0.3, "other": 0.4}, news: 0.2}, nil},
		"対象外":       {answers{topics: map[string]float64{"other": 0.9, "/Health": 0.1}, news: 0.5}, []record.Category{{Path: "/News", Probability: 0.5}}},
	} {
		if got := r.choose(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRetries(t *testing.T) {
	calls := 0
	r, waits := serve(t, "jev", Config{}, func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
		} else if calls == 2 {
			w.WriteHeader(529)
		} else {
			io.WriteString(w, namedReply)
		}
	})
	if _, e := r.Classify(context.Background(), Input{}); e != nil || calls != 3 || !reflect.DeepEqual(*waits, []time.Duration{7 * time.Second, 4 * time.Second}) {
		t.Fatal(e, calls, *waits)
	}
	for _, header := range []string{"", "3600"} {
		calls = 0
		r, _ = serve(t, "jev", Config{}, func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.Header().Set("Retry-After", header)
			w.WriteHeader(503)
		})
		var fatal FatalError
		if _, e := r.Classify(context.Background(), Input{}); e == nil || errors.As(e, &fatal) || (header == "") != (calls == maxAttempts) {
			t.Fatal(header, e, calls)
		}
	}
}

func TestFailures(t *testing.T) {
	for name, c := range map[string]struct {
		provider, body string
		status         int
		fatal          bool
	}{
		"鍵の誤り":      {"openai", `{"error":{"message":"Incorrect API key: secret-key"}}`, 401, true},
		"モデル名の誤り":   {"openai", `{"error":{"code":"model_not_found"}}`, 404, true},
		"一覧にない分類":   {"jev", `{"answers":{"topic":{"probabilities":{"/Bad":1}},"news":{"noul":0},"harmful":{"noul":0},"useless":{"noul":0}}}`, 200, false},
		"範囲外の確率":    {"jev", `{"answers":{"topic":{"probabilities":{"other":2}},"news":{"noul":0},"harmful":{"noul":0},"useless":{"noul":0}}}`, 200, false},
		"答えがない":     {"gemini", `{"answers":{}}`, 200, false},
		"答えがない（配列）": {"openai", `{"answers":[]}`, 200, false},
		"JSONでない":   {"jev", `<html>`, 200, false},
		"転送":        {"jev", ``, 302, true},
	} {
		r, _ := serve(t, c.provider, Config{}, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			io.WriteString(w, c.body)
		})
		_, e := r.Classify(context.Background(), Input{})
		var fatal FatalError
		if e == nil || errors.As(e, &fatal) != c.fatal || strings.Contains(e.Error(), "secret-key") {
			t.Errorf("%s: %v", name, e)
		}
	}
	for provider, reply := range map[string]struct {
		status int
		body   string
	}{
		"openai": {200, `{"answers":[{"type":"refusal","name":"topic"},{"type":"predicate","name":"news","probability":1}]}`},
		"gemini": {400, `{"error":{"code":"safety","message":"Request blocked"}}`},
	} {
		r, _ := serve(t, provider, Config{}, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(reply.status)
			io.WriteString(w, reply.body)
		})
		if res, e := r.Classify(context.Background(), Input{}); e != nil || res.Categories != nil || !res.Harmful || res.Classifier.Model == "" {
			t.Errorf("%sの判定拒否: %v %v", provider, res, e)
		}
	}
}

func TestNew(t *testing.T) {
	if c, e := New(Config{}, ""); e != nil || c != (Noop{}) {
		t.Error(c, e)
	}
	for _, c := range []struct {
		Config
		key string
	}{{Config{Provider: "jev"}, " "}, {Config{Provider: "jev"}, "a\nb"}, {Config{Provider: "x"}, "k"}, {Config{Provider: "jev", Threshold: 2}, "k"}} {
		if _, e := New(c.Config, c.key); e == nil {
			t.Errorf("受け入れました: %+v", c)
		}
	}
}
