FROM golang:1.25-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /agentlens ./cmd/agentlens

FROM alpine:3.21
WORKDIR /app
COPY --from=builder /agentlens /usr/local/bin/agentlens
COPY migrations ./migrations
COPY examples ./examples

EXPOSE 8080
ENTRYPOINT ["agentlens"]
CMD ["serve", "--addr", ":8080", "--auto-migrate"]
