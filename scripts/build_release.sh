#!/bin/sh
# 配布用の実行ファイルをdist/に作る。使い方: scripts/build_release.sh v0.1.0
set -eu
version=${1:?版を指定してください。例: scripts/build_release.sh v0.1.0}
source_url=${FWS_SOURCE_URL:-https://github.com/chinng-inta/flooding-web-search}
cd "$(dirname "$0")/.."
package=github.com/chinng-inta/flooding-web-search/internal/version
rm -rf dist
mkdir -p dist
# 対象はscripts/third_party_licenses.pyのTARGETSと合わせる。
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	name=fws_${version}_${os}_${arch}
	mkdir "dist/$name"
	GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath \
		-ldflags "-X $package.version=$version -X $package.source=$source_url" \
		-o "dist/$name/" ./cmd/fwsd ./cmd/fws
	cp LICENSE THIRD_PARTY_LICENSES.txt README.md CHANGELOG.md "dist/$name/"
	cp deploy/quickstart/config.example.yaml "dist/$name/"
	# ダブルクリックで始める起動ファイル。
	case $os in
	windows) cp deploy/launcher/start-fws.cmd "dist/$name/" ;;
	darwin) cp deploy/launcher/start-fws.command "dist/$name/" ;;
	*) cp deploy/launcher/start-fws.sh "dist/$name/" ;;
	esac
	mkdir "dist/$name/skills"
	cp -R skills/flooding-web-search "dist/$name/skills/"
	if [ "$os" = windows ]; then
		(cd dist && python3 -m zipfile -c "$name.zip" "$name")
	else
		tar -C dist -czf "dist/$name.tar.gz" "$name"
	fi
	rm -r "dist/$name"
done
(cd dist && sha256sum fws_* >SHA256SUMS)
