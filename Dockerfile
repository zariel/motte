FROM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build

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
