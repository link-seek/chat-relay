# syntax=docker/dockerfile:1
FROM golang:1.24-alpine AS build

ENV GOPROXY=https://goproxy.cn,direct \
    CGO_ENABLED=0

WORKDIR /src
COPY go.mod ./
COPY . .
RUN go mod tidy && \
    go build -trimpath -ldflags="-s -w" -o /out/relay ./cmd/relay

FROM gcr.io/distroless/static:nonroot

COPY --from=build /out/relay /relay

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/relay"]
