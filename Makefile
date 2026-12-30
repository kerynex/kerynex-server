.PHONY: build test generate

build:
	go build ./...

test:
	go test ./...

generate:
	@set -eu; cd proto; \
	if [ ! -e shared ]; then \
	  ln -s ../../kerynex-proto/proto/shared shared; \
	  trap 'rm -f shared' EXIT; \
	fi; \
	buf generate --template buf.gen.go.yaml; \
	buf generate --template buf.gen.grpc.yaml
