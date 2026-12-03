default: build

build:
	go build -o terraform-provider-fivenines

install: build
	mkdir -p ~/.terraform.d/plugins/registry.terraform.io/Five-Nines-io/fivenines/0.1.0/$$(go env GOOS)_$$(go env GOARCH)
	cp terraform-provider-fivenines ~/.terraform.d/plugins/registry.terraform.io/Five-Nines-io/fivenines/0.1.0/$$(go env GOOS)_$$(go env GOARCH)/

test:
	go test ./... -v

testacc:
	TF_ACC=1 go test ./internal/provider/ ./internal/client/ -v -timeout 120m

# Deletes every tf-acc- resource older than an hour in the organisation
# FIVENINES_API_KEY belongs to. SWEEP_FLAGS=-dry-run lists without deleting.
sweep:
	TF_ACC=1 go run ./cmd/tf-acc-sweep $(SWEEP_FLAGS)

fmt:
	go fmt ./...

docs:
	tfplugindocs generate --provider-name fivenines --rendered-provider-name terraform-provider-fivenines

.PHONY: default build install test testacc sweep fmt docs
