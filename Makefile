.PHONY: default lint test yaegi_test integration

# Yaegi version used by Traefik v3.8 to run plugins.
YAEGI_VERSION ?= v0.16.3

default: lint test yaegi_test

lint:
	golangci-lint run

test:
	go test -race -cover ./...

yaegi_test:
	go run github.com/traefik/yaegi/cmd/yaegi@$(YAEGI_VERSION) test -v .

integration:
	./test/integration/run.sh
