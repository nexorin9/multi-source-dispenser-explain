.PHONY: help build test test-bench vet demo clean all run

# Default target
help: ## Show this help
	@echo "multi-source-dispenser-explain · Makefile"
	@echo ""
	@echo "Targets:"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-15s %s\n", $$1, $$2}'

build: ## Compile disp CLI binary
	CGO_ENABLED=0 go build -trimpath -o ./disp ./cmd/dispense

test: ## Run all Go tests
	CGO_ENABLED=0 go test -count=1 ./...

test-bench: ## Run 1000-sample benchmark (P95 ≤ 3s, mem ≤ 300MB)
	CGO_ENABLED=0 go test -run TestScaleBench_1000_P95 -benchmem ./internal/align/...

vet: ## Run go vet
	go vet ./...

demo: ## Run 5-scenario demo (evaluate/verify/export/baseline/1000-sample)
	sh demo.sh

run: build ## Build and run disp --help
	./disp --help

clean: ## Remove build artifacts and runtime outputs
	rm -f disp
	rm -rf logs/ tmp/ out/scenario_*
	find . -maxdepth 4 -name "*.test" -delete
	find . -name "__pycache__" -type d -exec rm -rf {} + 2>/dev/null || true

all: vet test build ## Run vet, test, build
