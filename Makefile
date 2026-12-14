.PHONY: test test-race test-short vet fmt py-test build linux-amd64 image image-amd64 rehearsal check requirements clean

GO ?= go
IMAGE ?= hivestrike
TAG ?= dev
MIRROR ?= https://mirrors.aliyun.com/debian

# Everything the repository can check without a model key.
test:
	$(GO) test ./...

# The same with the race detector: the engine is a swarm of goroutines.
test-race:
	$(GO) test -race -count=1 ./...

# Skips the rehearsals that are run once per ablation switch.
test-short:
	$(GO) test -race -short -count=1 ./...

vet:
	$(GO) vet ./...
	gofmt -l .

fmt:
	gofmt -w cmd internal bench

# The MCP servers are plain Python; their tests need no pytest.
py-test:
	python3 mcp/run_tests.py

build:
	CGO_ENABLED=0 $(GO) build -o bin/hivestrike ./cmd/hivestrike

linux-amd64:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -ldflags="-s -w" -o bin/hivestrike-linux-amd64 ./cmd/hivestrike

# The image ends its build with a rehearsal against the built-in testbed.
image:
	docker build --build-arg DEBIAN_MIRROR=$(MIRROR) -t $(IMAGE):$(TAG) .

image-amd64:
	docker build --platform linux/amd64 --build-arg DEBIAN_MIRROR=$(MIRROR) -t $(IMAGE):$(TAG)-amd64 .

# Pin and hash the Python packages of the built image into requirements.txt.
# Read the diff before rebuilding with it.
requirements:
	docker run --rm --entrypoint pip $(IMAGE):$(TAG) freeze | python3 tools/freeze_requirements.py > requirements.tmp
	mv requirements.tmp requirements.txt

# The whole engine in the finished image, without a model key and without a platform.
rehearsal:
	docker run --rm $(IMAGE):$(TAG) -local -scripted -tick 300ms -duration 180s -until-solved -report /tmp/report.md

# Configuration, keys and wiring only.
check:
	docker run --rm -v $(PWD)/config.yaml:/app/config.yaml -v $(PWD)/config.example.yaml:/app/config.example.yaml:ro $(IMAGE):$(TAG) -check

clean:
	rm -rf bin
