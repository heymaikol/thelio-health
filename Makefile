PREFIX ?= /usr/local
DESTDIR ?=

.PHONY: build install uninstall check check-modules
build:
	./scripts/build

# Never build as root or silently replace an existing installation.
install:
	test -f bin/thelio-health
	test ! -e "$(DESTDIR)$(PREFIX)/bin/thelio-health"
	test ! -L "$(DESTDIR)$(PREFIX)/bin/thelio-health"
	install -Dm755 bin/thelio-health "$(DESTDIR)$(PREFIX)/bin/thelio-health"

# Refuse to remove a different binary. Keep the installed build for uninstall.
uninstall:
	cmp bin/thelio-health "$(DESTDIR)$(PREFIX)/bin/thelio-health"
	rm -- "$(DESTDIR)$(PREFIX)/bin/thelio-health"

check-modules:
	git rev-parse --show-toplevel
	go mod verify
	go mod tidy
	git diff --exit-code HEAD -- go.mod go.sum

check: check-modules
	test -z "$$(gofmt -l cmd internal)"
	go vet ./...
	go test ./...
	go test -race ./...
	python3 -m unittest discover -s scripts -p '*_test.py'
