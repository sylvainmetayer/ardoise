# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# Un binaire statique (SQLite en Go pur, pas de cgo) dans une image sans shell.
# Renovate épingle et met à jour les digests.
FROM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS base

# Le moteur et les modèles de lecture de ticket du site (-ocr-dir), hors du binaire : 28 Mo que seule l'image porte.
# Empreintes contrôlées au téléchargement : les modèles sont ceux de l'appli Android (release ocr-v1), le moteur
# est le paquet npm onnxruntime-web, dont trois fichiers suffisent. En changer : version et empreinte ensemble.
FROM base AS ocr
ADD --checksum=sha256:e87f9c62735df8d1452ba160015a6ea571f18669a41605b1030a7ade27314623 https://github.com/sylvainmetayer/ardoise/releases/download/ocr-v1/det.ort /ocr/det.ort
ADD --checksum=sha256:295347d794ad440e65c947dd7fff21c537993d1828a4267cf89c6a28345c9d3d https://github.com/sylvainmetayer/ardoise/releases/download/ocr-v1/rec.ort /ocr/rec.ort
ADD --checksum=sha256:bdccdb9fbb9ab537247c0c734e9b1d2b1b338b4f2a09faa58f0dc1cfa27c312c https://registry.npmjs.org/onnxruntime-web/-/onnxruntime-web-1.31.1.tgz /tmp/ort.tgz
RUN tar -xzf /tmp/ort.tgz -C /ocr --strip-components=2 package/dist/ort.wasm.min.js package/dist/ort-wasm-simd-threaded.mjs package/dist/ort-wasm-simd-threaded.wasm \
    && chmod -R a+rX /ocr
COPY android/app/src/main/assets/ocr/chars.txt /ocr/chars.txt

FROM base AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ardoise .

# distroless/static : certificats racine (appels ntfy en HTTPS), utilisateur sans droits.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /ardoise /ardoise
COPY --from=ocr /ocr /ocr
EXPOSE 8080
VOLUME /data
ENTRYPOINT ["/ardoise"]
CMD ["serve", "-db", "/data/ardoise.db", "-ocr-dir", "/ocr"]
