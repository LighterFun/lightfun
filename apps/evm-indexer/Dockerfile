FROM golang:1.24-alpine AS builder
ENV GOTOOLCHAIN=auto
WORKDIR /src
COPY apps/evm-indexer/go.mod apps/evm-indexer/go.sum* ./
RUN go mod download
COPY apps/evm-indexer/*.go apps/evm-indexer/*.sql ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/lighter-evm-indexer .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /out/lighter-evm-indexer /app/lighter-evm-indexer
ENV PORT=4020
ENV HOST=0.0.0.0
EXPOSE 4020
CMD ["/app/lighter-evm-indexer"]
