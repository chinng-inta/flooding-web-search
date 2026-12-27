// Package version は、このソフトウェアの版を返す。
package version

import "runtime/debug"

// versionはビルド時に -ldflags "-X …/internal/version.version=…" で入れる。
var version string

// sourceはこの版のソースコードの入手先。改造版を配る人は、ビルド時に
// -ldflags "-X …/internal/version.source=…" で自分の公開先に変える（docs/license.md）。
var source = "https://github.com/chinng-inta/flooding-web-search"

// Licenseは本ソフトウェアのライセンス。
const License = "AGPL-3.0-only"

// Sourceはソースコードの入手先を返す。
func Source() string { return source }

// Stringは版を返す。指定がなければGitのcommit、それもなければunknown。
func String() string {
	if version != "" {
		return version
	}
	revision, dirty := "", ""
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch {
			case s.Key == "vcs.revision":
				revision = s.Value[:min(12, len(s.Value))]
			case s.Key == "vcs.modified" && s.Value == "true":
				dirty = "-dirty"
			}
		}
	}
	if revision == "" {
		return "unknown"
	}
	return revision + dirty
}
