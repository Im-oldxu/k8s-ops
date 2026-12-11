ARG RUNTIME_INPUT=compiler
FROM node:24-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/src ./src
RUN npm run build

FROM scratch AS web-assets
COPY --from=web /src/web/dist /

FROM golang:1.27.3-bookworm AS compiler
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
COPY --from=web-assets / ./web/dist
RUN go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o /out/kubeatlas .

FROM ${RUNTIME_INPUT} AS runtime-input
FROM scratch AS runtime
ARG SOURCE_SHA256
ARG SOURCE_REVISION
LABEL org.opencontainers.image.title="KubeAtlas" \
      org.opencontainers.image.revision="${SOURCE_REVISION}" \
      io.kubeatlas.source.sha256="${SOURCE_SHA256}"
COPY --from=runtime-input --chmod=0555 /out/kubeatlas /kubeatlas
USER 65532:65532
EXPOSE 8443
ENTRYPOINT ["/kubeatlas"]
CMD ["-listen", ":8443", "-data-dir", "/data", "-tls-cert", "/run/kubeatlas/tls.crt", "-tls-key", "/run/kubeatlas/tls.key", "-master-key-file", "/run/kubeatlas/master.key", "-bootstrap-token-file", "/run/kubeatlas/bootstrap.token"]
