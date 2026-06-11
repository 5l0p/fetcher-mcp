BINARY := fetcher-mcp

.PHONY: build run test tidy clean install-browsers

build:
	go build -o $(BINARY) .

run: build
	./$(BINARY)

test:
	go test ./...

tidy:
	go mod tidy

install-browsers:
	@which google-chrome chromium-browser chromium 2>/dev/null | head -1 || \
	  { echo "No Chromium/Chrome found. Install with: sudo apt install chromium"; exit 1; }
	@echo "Browser found: $$(which google-chrome chromium-browser chromium 2>/dev/null | head -1)"

clean:
	rm -f $(BINARY)
