.PHONY: test test-go test-plugin build build-go build-plugin clean

test: test-go test-plugin

test-go:
	go test -race ./...

test-plugin:
	npm --prefix plugin test

build: build-go build-plugin

build-go:
	mkdir -p bin
	go build -o bin/figma-mcp ./cmd/figma-mcp

build-plugin:
	npm --prefix plugin run build

clean:
	rm -rf bin plugin/dist
