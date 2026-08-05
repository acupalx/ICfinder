.PHONY: run build build-prod test clean db db-stop

BINARY_NAME=icfinder
MAIN_PATH=./cmd/server/

.DEFAULT_GOAL := run

run: build db
	@echo "Starting server (debug mode)..."
	@echo "Sync pipeline: http://localhost:8080/sync"
	@echo "Unify review:  http://localhost:8080/unify"
	@echo "Main page:     http://localhost:8080/"
	@echo
	DB_PASSWORD=$${DB_PASSWORD:-1234} ./$(BINARY_NAME)

build:
	@echo "Building (debug)..."
	go build -tags debug -o $(BINARY_NAME) $(MAIN_PATH)

build-prod:
	@echo "Building (production)..."
	go build -o $(BINARY_NAME) $(MAIN_PATH)

db:
	@docker compose up -d db 2>/dev/null || docker-compose up -d db 2>/dev/null || echo "⚠ Docker not available — assuming PostgreSQL is running locally"
	@echo "Waiting for database..."
	@for i in 1 2 3 4 5 6 7 8 9 10; do \
		if pg_isready -h localhost -p 5432 -q 2>/dev/null \
			|| docker compose exec -T db pg_isready -U postgres -d icfinder -q 2>/dev/null \
			|| (echo > /dev/tcp/localhost/5432) 2>/dev/null; then \
			echo "✓ Database is ready"; \
			exit 0; \
		fi; \
		sleep 1; \
	done; \
	echo "✗ Database not reachable on localhost:5432"; \
	echo "  Install Docker and run: make db"; \
	echo "  Or start PostgreSQL manually"; \
	exit 1

db-stop:
	@docker compose down 2>/dev/null || docker-compose down 2>/dev/null || true

test:
	@echo "Running tests..."
	go test -v ./...

clean:
	@echo "Cleaning up..."
	go clean
	rm -f $(BINARY_NAME)
