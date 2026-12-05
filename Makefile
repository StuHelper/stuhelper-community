GOWORK ?= off
export GOWORK

.PHONY: setup hooks check test build
setup:
	LEFTHOOK=0 pnpm install --frozen-lockfile
hooks:
	pnpm run hooks
check:
	pnpm exec stuhelper-check repository
	pnpm exec stuhelper-check docs
	test -z "$$(gofmt -l .)"
	go vet ./...
	go test -race ./...
	go build ./...
	pnpm exec stuhelper-check workflows
test:
	go test -race -count=1 ./...
build:
	go build ./...
