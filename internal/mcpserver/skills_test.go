package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/chinng-inta/flooding-web-search/skills"
)

const skillURI = "skill://flooding-web-search/SKILL.md"

// skillClientは、Skills over MCPの独自のメソッドを呼べるクライアントを返す。
func skillClient(t *testing.T) *mcp.Client {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	if e := mcp.AddSendingCustomMethod[*listSkillsParams, *listSkillsResult](c, "skills/list"); e != nil {
		t.Fatal(e)
	}
	if e := mcp.AddSendingCustomMethod[*getSkillParams, *getSkillResult](c, "skills/get"); e != nil {
		t.Fatal(e)
	}
	return c
}

// verifyは、クライアントに義務づけられた検査（宣言、大きさ、ハッシュ、項目の一致）を行う。
func verify(t *testing.T, cs *mcp.ClientSession) {
	t.Helper()
	ctx := context.Background()
	caps := cs.InitializeResult().Capabilities
	if _, ok := caps.Extensions[skillsExtension]; !ok || caps.Resources == nil {
		t.Fatalf("宣言がない: %+v", caps)
	}
	list, e := mcp.CallCustomMethod[*listSkillsParams, *listSkillsResult](ctx, cs, "skills/list", &listSkillsParams{})
	if e != nil {
		t.Fatal(e)
	}
	if len(list.Skills) != 1 || list.ResultType != "complete" || list.TTLMs <= 0 || list.CacheScope != "public" {
		t.Fatalf("%+v", list)
	}
	skill := list.Skills[0]
	got, e := mcp.CallCustomMethod[*getSkillParams, *getSkillResult](ctx, cs, "skills/get", &getSkillParams{URI: skillURI})
	if e != nil || got.ResultType != "complete" || got.CacheScope != "public" || !reflect.DeepEqual(got.Skill, skill) {
		t.Fatalf("%+v %v", got, e)
	}
	if skill.URI != skillURI || skill.Resources == nil {
		t.Fatalf("%+v", skill)
	}
	files := map[string]string{}
	for _, r := range skill.Resources {
		res, e := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: r.URI})
		if e != nil || len(res.Contents) != 1 {
			t.Fatal(res, e)
		}
		text := res.Contents[0].Text
		sum := sha256.Sum256([]byte(text))
		if len(text) != r.Size || "sha256:"+hex.EncodeToString(sum[:]) != r.Digest || res.Contents[0].MIMEType != "text/markdown" {
			t.Fatalf("%sが一覧と違う", r.URI)
		}
		files[strings.TrimPrefix(r.URI, "skill://flooding-web-search/")] = text
	}
	front, e := frontmatter([]byte(files[skillFile]))
	if e != nil || !reflect.DeepEqual(front, skill.Frontmatter) {
		t.Fatal(front, e)
	}
	// 本文のリンク先は、すべて一覧に載っている。
	for _, m := range regexp.MustCompile(`\]\(([^)]+)\)`).FindAllStringSubmatch(files[skillFile], -1) {
		if files[path.Clean(m[1])] == "" {
			t.Fatalf("%sがない", m[1])
		}
	}
}

func TestSkillIsServedAsListed(t *testing.T) {
	s, e := New("http://127.0.0.1:1", http.DefaultClient)
	if e != nil {
		t.Fatal(e)
	}
	ct, st := mcp.NewInMemoryTransports()
	ss, e := s.Connect(context.Background(), st, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ss.Close()
	cs, e := skillClient(t).Connect(context.Background(), ct, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	verify(t, cs)

	for _, uri := range []string{"", "skill://other/SKILL.md", "skill://flooding-web-search", "skill://flooding-web-search/references/command-line.md"} {
		_, e := mcp.CallCustomMethod[*getSkillParams, *getSkillResult](context.Background(), cs, "skills/get", &getSkillParams{URI: uri})
		var r *jsonrpc.Error
		if !errors.As(e, &r) || r.Code != jsonrpc.CodeInvalidParams {
			t.Fatalf("%q: %v", uri, e)
		}
	}
	for _, uri := range []string{"skill://flooding-web-search/../skills.go", "skill://flooding-web-search/none.md"} {
		if _, e := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri}); e == nil {
			t.Fatalf("%qを読めた", uri)
		}
	}
}

func TestSkillOverHTTP(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	srv := remote(t, token)
	cs, e := skillClient(t).Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + Path, HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true,
	}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	verify(t, cs)
}

// Agent Skillsの仕様の制約。
func TestSkillFollowsTheFormat(t *testing.T) {
	s, e := New("http://127.0.0.1:1", http.DefaultClient)
	if e != nil {
		t.Fatal(e)
	}
	entry, e := addSkill(s, skills.FS, "flooding-web-search")
	if e != nil {
		t.Fatal(e)
	}
	allowed := map[string]int{"name": 64, "description": 1024, "license": 1024, "compatibility": 500}
	for k, v := range entry.Frontmatter {
		text, ok := v.(string)
		if limit, known := allowed[k]; !known || !ok || text == "" || utf8.RuneCountInString(text) > limit {
			t.Fatalf("%s: %v", k, v)
		}
	}
	if !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(entry.Frontmatter["name"].(string)) {
		t.Fatal(entry.Frontmatter["name"])
	}
}

func TestInvalidSkillsAreRefused(t *testing.T) {
	for name, body := range map[string]string{
		"項目がない":   "# x\n",
		"閉じていない":  "---\nname: a\ndescription: x\n",
		"名前が違う":   "---\nname: b\ndescription: x\n---\n",
		"説明がない":   "---\nname: a\n---\n",
		"YAMLが不正": "---\nname: [\n---\n",
	} {
		s := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "1"}, nil)
		if e := addSkills(s, fstest.MapFS{"a/SKILL.md": {Data: []byte(body)}}); e == nil {
			t.Fatalf("%s: 受け付けた", name)
		}
	}
}

func TestResultShape(t *testing.T) {
	b, e := json.Marshal(&listSkillsResult{skillResult{Cacheable: mcp.Cacheable{TTLMs: 1, CacheScope: "public"}, ResultType: "complete"}, []skillEntry{}})
	if e != nil || string(b) != `{"ttlMs":1,"cacheScope":"public","resultType":"complete","skills":[]}` {
		t.Fatal(string(b), e)
	}
}
