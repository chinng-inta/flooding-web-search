package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

// Skills over MCP（SEP-2640）。公式のGo SDKの対応が公開されたら置き換える（ADR-0018）。
const (
	skillsExtension = "io.modelcontextprotocol/skills"
	skillScheme     = "skill://"
	skillFile       = "SKILL.md"
	// 一覧はビルド時に決まる。ピアの更新が数分で伝わる長さにする。
	skillsTTLMs = 5 * 60 * 1000
)

type skillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

type skillEntry struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   []skillResource `json:"resources"`
}

// skillResultは、2026-07-28版以降の結果に必須の項目。SDKは独自のメソッドの結果には付けない。
type skillResult struct {
	mcp.ResultBase
	mcp.Cacheable
	ResultType string `json:"resultType"`
}

type listSkillsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type listSkillsResult struct {
	skillResult
	Skills []skillEntry `json:"skills"`
}

type getSkillParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type getSkillResult struct {
	skillResult
	Skill skillEntry `json:"skill"`
}

// addSkillsは、fsysの直下の各ディレクトリをスキルとして配る。
func addSkills(s *mcp.Server, fsys fs.FS) error {
	dirs, e := fs.ReadDir(fsys, ".")
	if e != nil {
		return e
	}
	entries := []skillEntry{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		entry, e := addSkill(s, fsys, d.Name())
		if e != nil {
			return fmt.Errorf("スキル%qが不正です: %w", d.Name(), e)
		}
		entries = append(entries, entry)
	}
	base := skillResult{Cacheable: mcp.Cacheable{TTLMs: skillsTTLMs, CacheScope: "public"}, ResultType: "complete"}
	if e := mcp.AddReceivingCustomMethod(s, "skills/list", func(_ context.Context, _ *mcp.ServerSession, p *listSkillsParams) (*listSkillsResult, error) {
		// 1ページで返すので、続きの位置を渡すことはない。
		if p != nil && p.Cursor != "" {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "cursorが不正です"}
		}
		return &listSkillsResult{base, entries}, nil
	}); e != nil {
		return e
	}
	return mcp.AddReceivingCustomMethod(s, "skills/get", func(_ context.Context, _ *mcp.ServerSession, p *getSkillParams) (*getSkillResult, error) {
		for _, entry := range entries {
			if p != nil && entry.URI == p.URI {
				return &getSkillResult{base, entry}, nil
			}
		}
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "スキルが見つかりません"}
	})
}

func addSkill(s *mcp.Server, fsys fs.FS, dir string) (skillEntry, error) {
	entry := skillEntry{URI: skillScheme + dir + "/" + skillFile}
	body, e := fs.ReadFile(fsys, path.Join(dir, skillFile))
	if e != nil {
		return entry, e
	}
	if entry.Frontmatter, e = frontmatter(body); e != nil {
		return entry, e
	}
	name, _ := entry.Frontmatter["name"].(string)
	description, _ := entry.Frontmatter["description"].(string)
	if name != dir || description == "" {
		return entry, fmt.Errorf("nameをディレクトリ名と同じにし、descriptionを書いてください")
	}
	e = fs.WalkDir(fsys, dir, func(file string, d fs.DirEntry, e error) error {
		if e != nil || d.IsDir() {
			return e
		}
		body, e := fs.ReadFile(fsys, file)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(body)
		uri := skillScheme + file
		entry.Resources = append(entry.Resources, skillResource{uri, "sha256:" + hex.EncodeToString(sum[:]), len(body)})
		r := &mcp.Resource{URI: uri, Name: path.Base(file), MIMEType: "text/markdown", Size: int64(len(body))}
		if uri == entry.URI {
			r.Name, r.Description = name, description
		}
		s.AddResource(r, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: r.MIMEType, Text: string(body)}}}, nil
		})
		return nil
	})
	return entry, e
}

// frontmatterは、SKILL.mdの先頭の---で挟まれた部分を読む。
func frontmatter(body []byte) (map[string]any, error) {
	rest, ok := bytes.CutPrefix(body, []byte("---\n"))
	head, _, found := bytes.Cut(rest, []byte("\n---\n"))
	if !ok || !found {
		return nil, fmt.Errorf("%sの先頭に、---で挟んだ項目がありません", skillFile)
	}
	var m map[string]any
	if e := yaml.Unmarshal(head, &m); e != nil {
		return nil, e
	}
	return m, nil
}
