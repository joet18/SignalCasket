PROTOC_VERSION := 3.21.12
PROTOC_GEN_GO_VERSION := v1.36.11
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
TOOLS_BIN := $(CURDIR)/.tools/bin

.PHONY: generate-proto

generate-proto:
	@test "$$(protoc --version)" = "libprotoc $(PROTOC_VERSION)" || { echo "protoc $(PROTOC_VERSION) is required" >&2; exit 1; }
	mkdir -p $(TOOLS_BIN)
	@if [ "$$($(TOOLS_BIN)/protoc-gen-go --version 2>/dev/null)" != "protoc-gen-go $(PROTOC_GEN_GO_VERSION)" ]; then GOBIN=$(TOOLS_BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION); fi
	@if [ "$$($(TOOLS_BIN)/protoc-gen-go-grpc --version 2>/dev/null)" != "protoc-gen-go-grpc $(patsubst v%,%,$(PROTOC_GEN_GO_GRPC_VERSION))" ]; then GOBIN=$(TOOLS_BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION); fi
	PATH="$(TOOLS_BIN):$$PATH" protoc -I . --go_out=. --go_opt=module=github.com/joet18/signalcasket --go-grpc_out=. --go-grpc_opt=module=github.com/joet18/signalcasket proto/signalcasket/v1/trailing.proto
