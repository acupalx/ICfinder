# build stage
FROM golang:1.25 AS builder

WORKDIR /app

# копіюємо go.mod і go.sum
COPY go.mod go.sum ./
RUN go mod download

# копіюємо весь код
COPY . .

# збираємо бінарник
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o app ./cmd/server

# runtime stage (менший образ)
FROM debian:bookworm-slim

WORKDIR /app

COPY --from=builder /app/app .

COPY ./web ./web
COPY ./cmd/server/config.json ./cmd/server/config.json
COPY ./db/*.json ./db/

EXPOSE 8080

CMD ["./app"]
