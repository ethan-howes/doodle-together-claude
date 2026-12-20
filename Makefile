.PHONY: run build test lint verify e2e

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

# Plays a full round in headless Chrome (needs Chrome installed).
e2e:
	go vet -tags e2e ./e2e/
	go test -tags e2e -count=1 ./e2e/
