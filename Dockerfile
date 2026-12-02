FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/stello ./cmd/stello

FROM alpine:3.21
RUN apk add --no-cache ca-certificates git openssh-client docker-cli docker-cli-compose

COPY --from=builder /out/stello /usr/local/bin/stello

EXPOSE 8080
VOLUME ["/var/lib/stello"]

ENTRYPOINT ["/usr/local/bin/stello"]
CMD ["--data-dir", "/var/lib/stello", "--addr", "0.0.0.0:8080"]
