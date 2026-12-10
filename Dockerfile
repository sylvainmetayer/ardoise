# Un binaire statique (SQLite en Go pur, pas de cgo) dans une image sans shell.
# Renovate épingle et met à jour les digests.
FROM golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ardoise .

# distroless/static : certificats racine (appels ntfy en HTTPS), utilisateur sans droits.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /ardoise /ardoise
EXPOSE 8080
VOLUME /data
ENTRYPOINT ["/ardoise"]
CMD ["serve", "-db", "/data/ardoise.db"]
