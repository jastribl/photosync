export MAKEFLAGS="-j 16"

.PHONY: run build_all clean check app-simple app-menubar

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

# Mac launchers (see macos/README.md): build into macos/dist/
# for copying to /Applications. Launch-on-demand, never at login.
app-simple:
	./macos/build-simple.sh

app-menubar:
	./macos/build-menubar.sh
