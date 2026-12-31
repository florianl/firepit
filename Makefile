.PHONY: build clean fmt lint test test-web fuzz vulncheck generate docker-build docker-run docker-clean

WEB_DIR := cmd/firepit/web
D3_JS := $(WEB_DIR)/d3.v7.min.js
D3_FLAMEGRAPH_JS := $(WEB_DIR)/d3-flamegraph.umd.min.js
D3_FLAMEGRAPH_CSS := $(WEB_DIR)/d3-flamegraph.css

generate: $(D3_JS) $(D3_FLAMEGRAPH_JS) $(D3_FLAMEGRAPH_CSS)

$(D3_JS):
	@mkdir -p $(WEB_DIR)
	curl -fsSL https://d3js.org/d3.v7.min.js -o $@

$(D3_FLAMEGRAPH_JS):
	@mkdir -p $(WEB_DIR)
	curl -fsSL https://cdn.jsdelivr.net/npm/d3-flame-graph@5.0.0/dist/d3-flamegraph.umd.min.js -o $@

$(D3_FLAMEGRAPH_CSS):
	@mkdir -p $(WEB_DIR)
	curl -fsSL https://cdn.jsdelivr.net/npm/d3-flame-graph@5.0.0/dist/d3-flamegraph.css -o $@

build: $(D3_JS) $(D3_FLAMEGRAPH_JS) $(D3_FLAMEGRAPH_CSS)
	go build -o firepit ./cmd/firepit

clean:
	go clean
	rm -f firepit $(D3_JS) $(D3_FLAMEGRAPH_JS) $(D3_FLAMEGRAPH_CSS)

fmt:
	go tool gofumpt -w .

lint:
	go tool staticcheck -checks=all -show-ignored -tests  ./...

test:
	go clean -testcache
	go test ./...

# Unit tests of the web UI helpers. Requires Node.js 20 or later.
# List files explicitly as node --test and shells differ in glob handling.
WEB_TESTS := $(wildcard cmd/firepit/web_test/*.test.js)
test-web:
	node --test $(WEB_TESTS)

# FUZZTIME is the duration per fuzz target.
FUZZTIME ?= 30s
fuzz:
	go test ./internal/profiler -run '^$$' -fuzz FuzzProtobufRequest -fuzztime $(FUZZTIME)
	go test ./internal/profiler -run '^$$' -fuzz FuzzJSONRequest -fuzztime $(FUZZTIME)

vulncheck:
	go tool govulncheck ./...

docker-build:
	docker build -t firepit .

# ARGS are the flags for firepit, for example ARGS="-gpu-view".
# Arguments after the image name replace its CMD, thus the command names the binary again.
ARGS ?=
docker-run: docker-build
	docker run -it --rm \
		-p 4317:4317 \
		-p 4318:4318 \
		-p 8080:8080 \
		firepit ./firepit $(ARGS)

docker-clean:
	docker stop firepit 2>/dev/null || true
	docker rm firepit 2>/dev/null || true
