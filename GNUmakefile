default: fmt lint build generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

test:
	go test -race -count=1 -cover -timeout=300s ./...

# Read-only acceptance tests against a real NAS (needs UNIFIDRIVE_URL,
# UNIFIDRIVE_USERNAME and UNIFIDRIVE_PASSWORD).
testacc:
	TF_ACC=1 go test -v -count=1 -run '^TestAcc' -timeout 30m ./internal/provider/

.PHONY: default build install lint generate fmt test testacc
