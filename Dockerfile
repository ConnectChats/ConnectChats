# syntax=docker/dockerfile:1
# ConnectChats self-hosted (selfhost/): the main program, and a bridge program per chat app (selfhost/bridges),
# built with the encryption core (go/) they seal with. Used by the release workflow, which publishes the image
# the deploy buttons start, and by docker-compose.yml.

# Signal's protocol library, which the Signal bridge links: the commit mautrix-signal v0.2611.0 pins as its
# libsignal submodule (the Go bindings accept no other version).
FROM rust:1-bookworm@sha256:e8e9a26557403bec5a37ba8b0c3f57ec0992f984ade7dee820071ab418a86b85 AS libsignal
RUN apt-get update && apt-get install -y --no-install-recommends cmake clang libclang-dev protobuf-compiler libprotobuf-dev git && rm -rf /var/lib/apt/lists/*
ARG LIBSIGNAL_COMMIT=904c8dc8216073b078a5f2f5090e3da8382e6a92
WORKDIR /libsignal
RUN git init -q . && git fetch -q --depth 1 https://github.com/signalapp/libsignal.git "$LIBSIGNAL_COMMIT" && git checkout -q FETCH_HEAD
RUN --mount=type=cache,target=/usr/local/cargo/registry --mount=type=cache,target=/libsignal/target \
    cargo build -p libsignal-ffi --profile=release && cp target/release/libsignal_ffi.a /libsignal_ffi.a

FROM golang:1.26-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS build
WORKDIR /src
COPY go/ go/
COPY selfhost/ selfhost/
ENV GOFLAGS=-trimpath
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd selfhost && CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/connectchats . && \
    for b in bluesky discord gmessages instagram line linkedin messenger x; do \
      (cd bridges/$b && CGO_ENABLED=0 go build -tags goolm -ldflags="-s -w" -o /out/bridges/bridge-$b .) || exit 1; \
    done
COPY --from=libsignal /libsignal_ffi.a /usr/local/lib/libsignal_ffi.a
RUN apt-get update && apt-get install -y --no-install-recommends zlib1g-dev && rm -rf /var/lib/apt/lists/*
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd selfhost/bridges/signal && CGO_ENABLED=1 LIBRARY_PATH=/usr/local/lib go build -tags goolm -ldflags="-s -w" -o /out/bridges/bridge-signal . && \
    mkdir -p /out/lib && cp /lib/*-linux-gnu/libz.so.1 /out/lib/

# The Signal bridge links C libraries, so the image has libc, and zlib beside the programs; the rest is static.
FROM gcr.io/distroless/cc-debian12:nonroot@sha256:9dac0a79194e45a7da0158a9c6da57b217585af0786db3845d1f0ec1a0dd182f
COPY --from=build /out/ /app/
ENV PORT=8080 BRIDGES_DIR=/app/bridges LD_LIBRARY_PATH=/app/lib
EXPOSE 8080
ENTRYPOINT ["/app/connectchats"]
