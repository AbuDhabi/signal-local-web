.PHONY: build build-fake run test vet fmt-check check clean

build:
	go build -o bin/signal-local-web ./cmd/server

build-fake:
	go build -o bin/fakedaemon ./cmd/fakedaemon

run:
	go run ./cmd/server

test:
	go test ./...

vet:
	go vet ./...

fmt-check:
	@files="$$(gofmt -l cmd internal)"; if [ -n "$$files" ]; then echo "not formatted (run gofmt -w cmd internal):"; echo "$$files"; exit 1; fi

check: fmt-check vet test build build-fake

clean:
	rm -rf bin data
