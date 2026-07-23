.PHONY: build test lint run clean

build:
	mkdir -p bin
	go build -buildvcs=false -o bin/kubernetes-cli ./cmd/kubernetes-cli

test:
	go test ./...

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...

run:
	go run -buildvcs=false ./cmd/kubernetes-cli $(ARGS)

clean:
	rm -rf bin
