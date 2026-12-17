FROM golang:1.27 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/motte ./cmd/motte

FROM gcr.io/distroless/static-debian13:nonroot

LABEL org.opencontainers.image.source="https://github.com/zariel/motte"
COPY --from=build /out/motte /usr/local/bin/motte
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/motte"]
