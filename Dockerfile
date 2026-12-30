# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:26-alpine AS portal
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci
COPY ui/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=portal /src/web/static/portal web/static/portal
# Cross-compile natively for the target platform (no QEMU emulation).
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /wtc ./cmd/wtc

FROM scratch
# CA bundle: the poller talks HTTPS to api.github.com.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /wtc /wtc
VOLUME /data
EXPOSE 8484
ENTRYPOINT ["/wtc"]
CMD ["serve", "--config", "/etc/wtc/wtc.yaml"]
