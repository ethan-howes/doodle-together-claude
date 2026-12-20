.PHONY: run build test lint verify

run:
	go run ./cmd/server

build:
	go build ./...

test:
	go test -race -count=1 ./...

lint:
	go vet ./...
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

verify: build lint test
