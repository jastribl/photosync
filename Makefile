export MAKEFLAGS="-j 16"

.PHONY: run build_all clean check app

# Default target: bare `make` builds the app, then starts it. The
# recipe only runs if the build succeeds, so a failed build never
# launches a stale binary.
run: build_all
	./bin/photosync

build_all:
	go build -o bin/photosync cmd/photosync/main.go

clean:
	find bin/ -type f -not -name .keep -delete
	rm -f out

check: build_all
	go vet ./...

# Mac menu bar launcher (see macos/README.md): builds
# Photosync.app into macos/dist/ for copying to /Applications.
# Resident icon, server off until Start; never at login by default.
app:
	./macos/build-app.sh
