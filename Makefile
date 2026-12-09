.PHONY: lint test yaegi_test vendor clean

export GO111MODULE=on

default: lint test yaegi_test

lint:
	golangci-lint run

test:
	go test -v -race -cover ./...

# Traefik runs plugins with the Yaegi interpreter, not the Go compiler.
yaegi_test:
	yaegi test -v .

vendor:
	go mod vendor

clean:
	rm -rf ./vendor
