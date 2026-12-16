FROM golang:1.26.11-alpine3.24 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/signalcasket ./cmd/signalcasket

FROM alpine:3.24.4

WORKDIR /data
RUN apk add --no-cache ca-certificates \
    && addgroup -S -g 10001 signalcasket \
    && adduser -S -u 10001 -G signalcasket signalcasket \
    && chown signalcasket:signalcasket /data
COPY --from=build /out/signalcasket /usr/local/bin/signalcasket
USER 10001:10001

EXPOSE 8080 50051
ENTRYPOINT ["/usr/local/bin/signalcasket"]
CMD ["--file", "/logs/application.log", "--http-addr", ":8080", "--grpc-addr", ":50051"]
