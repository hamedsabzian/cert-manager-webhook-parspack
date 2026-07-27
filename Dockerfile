# The build network is restricted; "|" (unlike ",") falls through on any proxy
# error, so a mirror returning 403 does not abort the download.
# aliyun goes first: goproxy.io answers 404 for golang.org/x/* from here.
ARG GOPROXY=https://mirrors.aliyun.com/goproxy|https://goproxy.io|https://repo.parspack.com/golang|direct

FROM golang:1.22-alpine AS build
ARG GOPROXY
ENV GOPROXY=${GOPROXY} CGO_ENABLED=0
RUN apk add --no-cache git
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go main_test.go ./
RUN go test ./... && go build -ldflags="-s -w" -o /webhook .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /webhook /webhook
USER 1000:1000
ENTRYPOINT ["/webhook"]
