# Build: static binary, no cgo.
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gatehouse ./cmd/gatehouse

# Run: nothing but the binary and CA certificates (for https webhooks), as a non-root user.
# Time zones need no files here: the binary embeds them (time/tzdata in cmd/gatehouse).
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/gatehouse /gatehouse
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/gatehouse"]
