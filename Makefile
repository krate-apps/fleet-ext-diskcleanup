.PHONY: build pack
build:
	mkdir -p bin
	go build -trimpath -o bin/diskcleanup-worker ./cmd/diskcleanup-worker

pack:
	bash scripts/pack.sh dist
