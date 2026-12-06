.PHONY: build vet docker release

build:
	go build -trimpath -o witchmail .

vet:
	go vet ./...

docker:
	docker build -t witchmail .

release:
	mkdir -p dist
	GOOS=linux GOARCH=amd64 go build -trimpath -o dist/witchmail-linux-amd64 .
	GOOS=linux GOARCH=arm64 go build -trimpath -o dist/witchmail-linux-arm64 .
	GOOS=darwin GOARCH=amd64 go build -trimpath -o dist/witchmail-darwin-amd64 .
	GOOS=darwin GOARCH=arm64 go build -trimpath -o dist/witchmail-darwin-arm64 .
	GOOS=windows GOARCH=amd64 go build -trimpath -o dist/witchmail-windows-amd64.exe .
