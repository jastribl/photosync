export MAKEFLAGS="-j 16"

# The targets are phony: findmissing and createalbumui are also package directories, and
# without this make would see the directory and call the target done.
.PHONY: build_all clean createalbum createalbumui findmissing labelphotos labelui photosync sortlocal suggestnames check

build_all: \
	createalbum \
	createalbumui \
	findmissing \
	labelphotos \
	labelui \
	photosync \
	sortlocal \
	suggestnames

clean:
	find bin/ -type f -not -name .keep -delete
	rm -f out

createalbum:
	go build -o bin/$@ cmd/$@/main.go

createalbumui:
	go build -o bin/$@ cmd/$@/main.go

findmissing:
	go build -o bin/$@ cmd/$@/main.go

labelphotos:
	go build -o bin/$@ cmd/$@/main.go

labelui:
	go build -o bin/$@ cmd/$@/main.go

photosync:
	go build -o bin/$@ cmd/$@/main.go

sortlocal:
	go build -o bin/$@ cmd/$@/main.go

suggestnames:
	go build -o bin/$@ cmd/$@/main.go

check: build_all
	go vet ./...