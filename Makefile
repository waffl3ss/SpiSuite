BINARY := SpiSuite

.PHONY: build test vet clean run tidy

build:
	go build -o $(BINARY) .

test:
	go test ./...

vet:
	go vet ./...

tidy:
	go mod tidy

run: build
	./$(BINARY) $(ARGS)

clean:
	rm -f $(BINARY) $(BINARY).exe
