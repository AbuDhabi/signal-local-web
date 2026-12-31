.PHONY: build run test vet check clean

build:
	go build -o bin/signal-local-web ./cmd/server

run:
	go run ./cmd/server

test:
	go test ./...

vet:
	go vet ./...

check: vet test build

clean:
	rm -rf bin data
