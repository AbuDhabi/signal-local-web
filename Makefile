.PHONY: build build-fake run test vet check clean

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

check: vet test build build-fake

clean:
	rm -rf bin data
