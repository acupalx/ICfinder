.PHONY: run build test clean

BINARY_NAME=icfinder
MAIN_PATH=cmd/server/main.go

.DEFAULT_GOAL := run

run: build
	@echo "Starting server..."
	@echo "Check Upsert: http://localhost:8080/sync"
	@echo "Main page:    http://localhost:8080/"
	@echo
	./$(BINARY_NAME)

build:
	@echo "Building..."
	go build -o $(BINARY_NAME) $(MAIN_PATH)

test:
	@echo "Running tests..."
	go test -v ./...

clean:
	@echo "Cleaning up..."
	go clean
	rm -f $(BINARY_NAME)
