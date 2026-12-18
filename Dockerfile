FROM golang:1.27@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/motte ./cmd/motte

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

LABEL org.opencontainers.image.source="https://github.com/zariel/motte"
COPY --from=build /out/motte /usr/local/bin/motte
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/motte"]
