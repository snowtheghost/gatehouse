# Test-only webhook receiver (see main.go).
FROM golang:1.25 AS build
WORKDIR /src
COPY main.go .
RUN CGO_ENABLED=0 go build -trimpath -o /receiver main.go

FROM scratch
COPY --from=build /receiver /receiver
USER 65532:65532
ENTRYPOINT ["/receiver"]
