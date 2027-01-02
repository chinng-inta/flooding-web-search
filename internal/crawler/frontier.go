package crawler

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.etcd.io/bbolt"
	"golang.org/x/net/publicsuffix"

	"github.com/chinng-inta/flooding-web-search/internal/urlnorm"
)

const (
	maxHosts        = 200000
	maxHostQueue    = 200 // 1ホストで順番を待つURLの上限
	maxHostFailures = 3   // 3回続けて失敗したホストは、もう選ばない
	webURLBytes     = 512
)

var (
	hostBucket  = []byte("hosts")
	queueBucket = []byte("queue") // ホスト + 0 + 連番 → URL
	seenBucket  = []byte("seen")
	metaBucket  = []byte("meta")
)

// hostはホストごとの記録。リンク元の多いホストから先に回る。
type host struct {
	Refs     int `json:"refs"`     // リンクしていた別のドメインの訪問の数
	Visits   int `json:"visits"`   // 回った回数
	Pages    int `json:"pages"`    // 取得のために取り出したURLの数
	Queued   int `json:"queued"`   // 待っているURLの数
	Failures int `json:"failures"` // 続けて失敗した回数
}

// frontierは、まだ取得していないURLと、一度見つけたURLを、実行をまたいで覚える。
type frontier struct {
	db      *bbolt.DB
	exclude []string
	maxPage int
}

func openFrontier(path string, exclude []string, maxPages int) (*frontier, error) {
	if e := os.MkdirAll(filepath.Dir(path), 0o700); e != nil {
		return nil, e
	}
	db, e := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: time.Second})
	if e != nil {
		return nil, fmt.Errorf("巡回の記録%sを開けません。別のfws crawlが動いていないか確かめてください: %w", path, e)
	}
	e = db.Update(func(tx *bbolt.Tx) error {
		for _, b := range [][]byte{hostBucket, queueBucket, seenBucket, metaBucket} {
			if _, e := tx.CreateBucketIfNotExists(b); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		db.Close()
		return nil, e
	}
	return &frontier{db, exclude, maxPages}, nil
}

// domainOfは、登録できる単位のドメインを返す。サブドメインを無数に作るサイトに、巡回を占められないため。
func domainOf(origin string) string {
	u, e := url.Parse(origin)
	if e != nil {
		return origin
	}
	name := u.Hostname()
	if d, e := publicsuffix.EffectiveTLDPlusOne(name); e == nil {
		return d
	}
	return name
}

var notPages = []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".svg", ".ico", ".css", ".js", ".json", ".xml", ".rss", ".pdf", ".zip", ".gz", ".tar", ".7z", ".exe", ".dmg", ".apk", ".mp3", ".mp4", ".webm", ".avi", ".mov", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".csv", ".woff", ".woff2"}

// excludedは、集めないドメインか、その下の名前かを返す。
func (f *frontier) excluded(name string) bool {
	return slices.ContainsFunc(f.exclude, func(x string) bool { return name == x || strings.HasSuffix(name, "."+x) })
}

// visitableは、originを回ってよいかを返す。待っているURLは、除外を決める前に加えたものかもしれないので、回る前にも調べる。
func (f *frontier) visitable(origin string) bool {
	u, e := url.Parse(origin)
	return e == nil && !f.excluded(u.Hostname())
}

// wantedは、Web全体の巡回で取得する候補かを返す。
func (f *frontier) wanted(target string) bool {
	u, e := url.Parse(target)
	if e != nil || target == "" || len(target) > webURLBytes || u.Port() != "" {
		return false
	}
	name, path := u.Hostname(), strings.ToLower(u.Path)
	if net.ParseIP(name) != nil || !strings.Contains(name, ".") || strings.Contains(name, ":") {
		return false
	}
	if f.excluded(name) {
		return false
	}
	for _, x := range notPages {
		if strings.HasSuffix(path, x) {
			return false
		}
	}
	return true
}

func readHost(tx *bbolt.Tx, origin string) (h host, ok bool) {
	b := tx.Bucket(hostBucket).Get([]byte(origin))
	return h, b != nil && json.Unmarshal(b, &h) == nil
}

func writeHost(tx *bbolt.Tx, origin string, h host) error {
	b, e := json.Marshal(h)
	if e != nil {
		return e
	}
	return tx.Bucket(hostBucket).Put([]byte(origin), b)
}

// addは、見つけたURLを加える。fromはリンク元のホストで、種から加えるときは空。
func (f *frontier) add(from string, links []string, counted map[string]bool) error {
	return f.db.Update(func(tx *bbolt.Tx) error {
		seen, queue := tx.Bucket(seenBucket), tx.Bucket(queueBucket)
		room := maxHosts
		if m := tx.Bucket(metaBucket).Get([]byte("hosts")); m != nil {
			room -= int(binary.BigEndian.Uint64(m))
		}
		added := 0
		for _, link := range links {
			if !f.wanted(link) {
				continue
			}
			o := origin(link)
			h, known := readHost(tx, o)
			if !known {
				if added >= room {
					continue
				}
				added++
			}
			changed := !known
			if o != from && !counted[o] && domainOf(o) != domainOf(from) {
				counted[o] = true
				h.Refs++
				changed = true
			}
			key, e := urlnorm.Normalize(link)
			if e != nil {
				continue
			}
			sum := sha256.Sum256([]byte(key))
			if h.Queued < maxHostQueue && h.Pages+h.Queued < f.maxPage && seen.Get(sum[:16]) == nil {
				n, e := queue.NextSequence()
				if e != nil {
					return e
				}
				if e := queue.Put(binary.BigEndian.AppendUint64(append([]byte(o), 0), n), []byte(link)); e != nil {
					return e
				}
				if e := seen.Put(sum[:16], nil); e != nil {
					return e
				}
				h.Queued++
				changed = true
			}
			if changed {
				if e := writeHost(tx, o, h); e != nil {
					return e
				}
			}
		}
		if added == 0 {
			return nil
		}
		return tx.Bucket(metaBucket).Put([]byte("hosts"), binary.BigEndian.AppendUint64(nil, uint64(maxHosts-room+added)))
	})
}

// pickは、次に回るホストを最大nだけ選ぶ。回った回数の少ない順、リンク元の多い順。
// 同じ順位では、名前の順だとhttpのサイトなどに偏るので、名前のハッシュの順にする。
// skipにあるドメインと、除外したドメインは選ばない。待っているURLは残し、除外をやめたら続きから回る。
// 選んだドメインはskipに加える。
func (f *frontier) pick(n int, skip map[string]bool) ([]string, error) {
	type candidate struct {
		origin string
		order  [sha256.Size]byte
		host
	}
	var all []candidate
	e := f.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(hostBucket).ForEach(func(k, v []byte) error {
			var h host
			if e := json.Unmarshal(v, &h); e != nil {
				return e
			}
			if h.Queued > 0 && h.Failures < maxHostFailures && f.visitable(string(k)) {
				all = append(all, candidate{string(k), sha256.Sum256(k), h})
			}
			return nil
		})
	})
	if e != nil {
		return nil, e
	}
	slices.SortFunc(all, func(a, b candidate) int {
		if a.Visits != b.Visits {
			return a.Visits - b.Visits
		}
		if a.Refs != b.Refs {
			return b.Refs - a.Refs
		}
		return bytes.Compare(a.order[:], b.order[:])
	})
	var out []string
	for _, c := range all {
		if len(out) == n {
			break
		}
		if d := domainOf(c.origin); !skip[d] {
			skip[d] = true
			out = append(out, c.origin)
		}
	}
	return out, nil
}

// popは、ホストで待っているURLを1つ取り出す。なければ空を返す。
func (f *frontier) pop(origin string) (target string, e error) {
	e = f.db.Update(func(tx *bbolt.Tx) error {
		prefix := append([]byte(origin), 0)
		c := tx.Bucket(queueBucket).Cursor()
		k, v := c.Seek(prefix)
		if !strings.HasPrefix(string(k), string(prefix)) {
			return nil
		}
		target = string(v)
		if e := c.Delete(); e != nil {
			return e
		}
		h, _ := readHost(tx, origin)
		h.Queued--
		h.Pages++
		return writeHost(tx, origin, h)
	})
	return target, e
}

// finishは、1回の訪問の結果を残す。
func (f *frontier) finish(origin string, failed bool) error {
	return f.db.Update(func(tx *bbolt.Tx) error {
		h, _ := readHost(tx, origin)
		h.Visits++
		if failed {
			h.Failures++
		} else {
			h.Failures = 0
		}
		return writeHost(tx, origin, h)
	})
}
