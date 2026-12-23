.PHONY: test test-race test-short vet fmt py-test build linux-amd64 image image-amd64 hosted-image hosted-export local-run rehearsal check requirements clean

GO ?= go
IMAGE ?= hivestrike
TAG ?= dev
HOSTED_TAG ?= tsecbench-v8.5-amd64
HOSTED_ARCHIVE ?= dist/$(IMAGE)-$(HOSTED_TAG).tar.gz
MIRROR ?= https://mirrors.tuna.tsinghua.edu.cn/debian
ENV_FILE ?= .env
VPN ?=
DATA_VOL ?= hivestrike-local-data
UI_PORT ?= 8765
LOCAL_GATEWAY ?= https://modelservice.jdcloud.com/v1
LOCAL_MODE ?= ui
LOCAL_TRANSLATE ?= 1
LOCAL_CHALLENGES ?=
LOCAL_BUDGET ?= 45m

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

# Build the linux/amd64 hosted competition image (zero secrets, unified config.tsecbench.yaml).
hosted-image:
	docker build --platform linux/amd64 --build-arg DEBIAN_MIRROR=$(MIRROR) --build-arg CONFIG_FILE=config.tsecbench.yaml -t $(IMAGE):$(HOSTED_TAG) .

# Export the linux/amd64 hosted image as a gzipped tar archive and assert <= 3 GB.
hosted-export:
	mkdir -p $(dir $(HOSTED_ARCHIVE))
	docker save $(IMAGE):$(HOSTED_TAG) | gzip -6 > $(HOSTED_ARCHIVE)
	@SIZE=$$(stat -f%z $(HOSTED_ARCHIVE) 2>/dev/null || stat -c%s $(HOSTED_ARCHIVE)); \
	  echo "Exported $(HOSTED_ARCHIVE) ($$((SIZE / 1048576)) MiB / $$SIZE bytes)"; \
	  test "$$SIZE" -lt 3221225472 || { echo "ERROR: archive exceeds 3 GiB limit" >&2; exit 1; }

# Run the exact same image locally with VPN auto-detection, direct model gateway override, and Web UI.
# Example: make local-run TAG=tsecbench-v7-amd64 VPN=/path/to/task.ovpn LOCAL_CHALLENGES=b-02,c-03
local-run:
	docker run --rm -it \
	  --pids-limit=16384 \
	  --env-file $(ENV_FILE) \
	  -e LLM_GATEWAY_URL=$(LOCAL_GATEWAY) \
	  -e HIVESTRIKE_MODE=$(LOCAL_MODE) \
	  -e HIVESTRIKE_UI_TRANSLATE=$(LOCAL_TRANSLATE) \
	  -e HIVESTRIKE_UI_LISTEN=127.0.0.1:8766 \
	  -e HIVESTRIKE_UI_FORWARD_PORT=$(UI_PORT) \
	  -e HIVESTRIKE_CHALLENGES=$(LOCAL_CHALLENGES) \
	  -e HIVESTRIKE_CHALLENGE_BUDGET=$(LOCAL_BUDGET) \
	  -p 127.0.0.1:$(UI_PORT):$(UI_PORT) \
	  -v $(DATA_VOL):/var/lib/hivestrike \
	  $(if $(VPN),--cap-add=NET_ADMIN --device=/dev/net/tun -v $(VPN):/run/vpn-src/task.ovpn:ro,) \
	  $(IMAGE):$(TAG)

# Pin and hash the Python packages of the built image into requirements.txt.
# Read the diff before rebuilding with it.
requirements:
	docker run --rm --entrypoint pip $(IMAGE):$(TAG) freeze | python3 tools/freeze_requirements.py > requirements.tmp
	mv requirements.tmp requirements.txt

# The whole engine in the finished image, without a model key and without a platform.
rehearsal:
	docker run --rm $(IMAGE):$(TAG) -local -target local -scripted -tick 300ms -duration 180s -until-solved -report /tmp/report.md

# Configuration, keys and wiring only.
check:
	docker run --rm -v $(PWD)/config.yaml:/app/config.yaml -v $(PWD)/config.example.yaml:/app/config.example.yaml:ro $(IMAGE):$(TAG) -check

clean:
	rm -rf bin
