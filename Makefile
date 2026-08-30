.PHONY: build test generate check

build:
	go build -o bin/gravcms ./cmd/gravcms

test:
	go test ./...

generate:
	go run ./tools/genmanifest

check:
	go vet ./...
	go run ./tools/genmanifest -check
	go test ./...
