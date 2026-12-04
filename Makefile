GO      ?= go
BUILD   ?= $(shell git rev-parse --short HEAD 2>/dev/null || date +%s)
GOROOT_ := $(shell $(GO) env GOROOT)

.PHONY: all test vet cli site serve clean

all: test site

test:
	$(GO) vet ./...
	GOOS=js GOARCH=wasm $(GO) vet ./cmd/wasm
	$(GO) test ./...

cli:
	$(GO) build -trimpath -ldflags="-s -w" -o bin/fileaked ./cmd/fileaked

# Static site for GitHub Pages (also works from any static file server).
site:
	rm -rf site && mkdir -p site
	GOOS=js GOARCH=wasm $(GO) build -trimpath -ldflags="-s -w" -o site/fileaked.wasm ./cmd/wasm
	gzip -9 -n -k -f site/fileaked.wasm
	cp "$(GOROOT_)/lib/wasm/wasm_exec.js" site/wasm_exec.js
	cp web/i18n.js web/style.css web/worker.js web/logo.svg web/favicon.svg site/
	cp -R web/fonts site/fonts
	sed "s|'./i18n.js'|'./i18n.js?v=$(BUILD)'|" web/app.js > site/app.js
	sed 's/__BUILD__/$(BUILD)/g' web/index.html > site/index.html
	touch site/.nojekyll

serve: site
	@echo "http://localhost:8080"
	python3 -m http.server 8080 --directory site

clean:
	rm -rf site bin
