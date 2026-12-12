# SPDX-License-Identifier: GPL-3.0-or-later

FROM --platform=$BUILDPLATFORM node:22-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY client/go.mod client/go.mod
RUN go mod download
COPY . .
COPY --from=ui /src/web/dist ./web/dist
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -tags ui -trimpath -ldflags "-s -w -X github.com/Work-Fort/Hive/cmd.Version=${VERSION}" \
    -o /out/hive .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=build /out/hive /usr/local/bin/hive
ENTRYPOINT ["hive"]
CMD ["daemon"]
