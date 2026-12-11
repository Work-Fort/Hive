# SPDX-License-Identifier: GPL-3.0-or-later

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY client/go.mod client/go.mod
RUN go mod download
COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X github.com/Work-Fort/Hive/cmd.Version=${VERSION}" \
    -o /out/hive .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
COPY --from=build /out/hive /usr/local/bin/hive
ENTRYPOINT ["hive"]
CMD ["daemon"]
