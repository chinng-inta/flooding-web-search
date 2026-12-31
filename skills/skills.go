// Package skillsは、AIエージェントに配るスキル（Agent Skills形式）をプログラムから使えるようにする。
// ディレクトリ名は、SKILL.mdのnameと同じにする。
package skills

import "embed"

// FSは、スキルごとのディレクトリを持つ。
//
//go:embed flooding-web-search
var FS embed.FS
