default: build

build:
	go build -o terraform-provider-fivenines

install: build
	mkdir -p ~/.terraform.d/plugins/registry.terraform.io/Five-Nines-io/fivenines/0.1.0/$$(go env GOOS)_$$(go env GOARCH)
	cp terraform-provider-fivenines ~/.terraform.d/plugins/registry.terraform.io/Five-Nines-io/fivenines/0.1.0/$$(go env GOOS)_$$(go env GOARCH)/

test:
	go test ./... -v

# The dedicated acceptance organisation (slug s2mdakqn). testacc and sweep
# refuse a FIVENINES_API_KEY of any other organisation.
FIVENINES_ACC_ORG_ID ?= 1902

testacc:
	TF_ACC=1 FIVENINES_ACC_ORG_ID=$(FIVENINES_ACC_ORG_ID) go run ./cmd/tf-acc-sweep -check-org
	TF_ACC=1 go test ./internal/provider/ ./internal/client/ -v -timeout 120m

# Deletes every tf-acc- resource older than an hour in the acceptance
# organisation. SWEEP_FLAGS=-dry-run lists without deleting.
sweep:
	TF_ACC=1 FIVENINES_ACC_ORG_ID=$(FIVENINES_ACC_ORG_ID) go run ./cmd/tf-acc-sweep $(SWEEP_FLAGS)

fmt:
	go fmt ./...

docs:
	tfplugindocs generate --provider-name fivenines --rendered-provider-name terraform-provider-fivenines

.PHONY: default build install test testacc sweep fmt docs
