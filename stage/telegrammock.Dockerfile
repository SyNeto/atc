# stage/telegrammock.Dockerfile — imagen del mock standalone de la Bot API.
# El contexto de build es la raíz del repo (ver stage/compose.yaml).
# syntax=docker/dockerfile:1
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/telegrammock ./cmd/telegrammock

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/telegrammock /telegrammock
EXPOSE 8089
ENTRYPOINT ["/telegrammock"]
