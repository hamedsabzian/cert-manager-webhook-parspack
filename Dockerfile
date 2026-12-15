# Override with --build-arg GOPROXY=... (use "|" instead of "," between mirrors to
# fall through on any proxy error) if the default is unreachable from your network.
ARG GOPROXY=https://proxy.golang.org,direct

FROM golang:1.22-alpine AS build
ARG GOPROXY
ENV GOPROXY=${GOPROXY} CGO_ENABLED=0
RUN apk add --no-cache git
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go main_test.go ./
RUN go test ./... && go build -ldflags="-s -w" -o /webhook .

FROM alpine:3.25
RUN apk add --no-cache ca-certificates
COPY --from=build /webhook /webhook
USER 1000:1000
ENTRYPOINT ["/webhook"]
