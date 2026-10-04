FROM golang:1.27.1-bookworm AS builder

WORKDIR /src

ENV GOPROXY="https://proxy.golang.org|direct"

COPY go.mod go.sum ./

RUN go env GOPROXY && go mod download

COPY . .

RUN CGO_ENABLED=0 \
    GOOS=linux \
    GOARCH=amd64 \
    go build \
    -trimpath \
    -o /out/thesis-scheduler \
    ./cmd/scheduler


FROM alpine:3.22

COPY --from=builder \
    /out/thesis-scheduler \
    /usr/local/bin/thesis-scheduler

ENTRYPOINT ["/usr/local/bin/thesis-scheduler"]