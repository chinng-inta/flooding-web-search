.PHONY: build test lint licenses e2e up down dist
build:
	CGO_ENABLED=0 go build ./...
	deps=$$(CGO_ENABLED=0 go list -deps ./cmd/...) || exit $$?; ! printf '%s\n' "$$deps" | grep -q go-faiss
	CGO_ENABLED=0 go build -trimpath -o bin/fwsd ./cmd/fwsd
	CGO_ENABLED=0 go build -trimpath -o bin/fws ./cmd/fws
test:
	CGO_ENABLED=0 go test ./...
	python3 scripts/test_categories.py
	python3 scripts/build_plugins.py --check
	python3 scripts/test_build_plugins.py
lint:
	go vet ./...
	test -z "$$(gofmt -l cmd internal)"
licenses:
	python3 scripts/third_party_licenses.py --check
e2e:
	python3 scripts/e2e.py
	python3 scripts/e2e_exclusion.py
# 例: make dist VERSION=v0.1.0
dist:
	scripts/build_release.sh $(VERSION)
up:
	docker compose -p fws-mvp -f deploy/compose/compose.yaml up -d --build
down:
	docker compose -p fws-mvp -f deploy/compose/compose.yaml down
