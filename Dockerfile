# Build stage
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
RUN CGO_ENABLED=0 go build \
    -ldflags="-s -w \
      -X github.com/HMetcalfeW/cartographer/cmd/version.Version=${VERSION} \
      -X github.com/HMetcalfeW/cartographer/cmd/version.Commit=${COMMIT} \
      -X github.com/HMetcalfeW/cartographer/cmd/version.Date=${DATE}" \
    -o /cartographer .

# Final stage
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN apk --no-cache add ca-certificates helm
RUN mkdir /output
COPY --from=builder /cartographer /usr/local/bin/cartographer
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]