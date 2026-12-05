# Build context: the engine module root (engine/), so go.mod/go.sum are available.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY testapp ./testapp
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/testapp ./testapp

FROM alpine:3.22
RUN adduser -D -u 10001 app
USER app
COPY --from=build /out/testapp /usr/local/bin/testapp
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/testapp"]
