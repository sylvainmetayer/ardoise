# Un binaire statique (SQLite en Go pur, pas de cgo) dans une image sans shell.
# Renovate épingle et met à jour les digests.
FROM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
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
