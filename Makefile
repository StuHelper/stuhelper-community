GOWORK ?= off
export GOWORK

.PHONY: setup hooks generate check test build
setup:
	LEFTHOOK=0 pnpm install --frozen-lockfile
hooks:
	pnpm run hooks
generate:
	node scripts/generate.mjs
check:
	test -n "$(STUHELPER_COMMUNITY_TEST_DSN)" || (echo "Use scripts/check-with-postgres.sh"; exit 1)
	pnpm exec stuhelper-check repository
	pnpm exec stuhelper-check contracts
	pnpm exec stuhelper-check docs
	node scripts/generate.mjs --check
	pnpm exec stuhelper-check standards --gates=go-pgxpool,go-sqlc,go-outbox,go-etag --require-l3-cache --require-outbox
	test -z "$$(find . -name '*.go' -not -path './node_modules/*' -not -name '*.gen.go' -not -name '*.sql.go' -exec gofmt -l {} +)"
	go vet ./...
	go test -race ./...
	go build ./...
	pnpm exec stuhelper-check workflows
test:
	go test -race -count=1 ./...
build:
	go build ./...
