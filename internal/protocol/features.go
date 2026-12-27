package protocol

import (
	"regexp"
	"slices"

	"github.com/chinng-inta/flooding-web-search/internal/config"
)

// Featuresは、このピアが対応する任意機能。3.0の必須機能（結果の署名など）は載せない。
// 版を上げずに足せる機能ができたときに名前を加える。今は空。
var Features = []string{}

var featurePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ValidFeaturesは書式と量だけを確かめる。知らない名前は不正ではない。
func ValidFeatures(features []string) bool {
	return len(features) <= config.MaxFeatures && !slices.ContainsFunc(features, func(f string) bool {
		return len(f) > config.MaxFeatureBytes || !featurePattern.MatchString(f)
	})
}

// CommonFeaturesは双方が対応する機能だけを、名前順に重複なく返す。
func CommonFeatures(own, peer []string) []string {
	var out []string
	for _, f := range own {
		if slices.Contains(peer, f) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
