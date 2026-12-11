# CekServis WhatsApp worker. Sesi WhatsApp disimpan di /app/data (volume).
# go-sqlite3 butuh CGO, jadi build di Debian lalu jalan di distroless/base (glibc).

FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/wa-worker . \
 && mkdir -p /out/data

FROM gcr.io/distroless/base-debian12:nonroot
WORKDIR /app
COPY --from=build /out/wa-worker /app/wa-worker
# Volume kosong pertama kali ikut kepemilikan ini (user nonroot 65532).
COPY --from=build --chown=65532:65532 /out/data /app/data
ENV HTTP_ADDR=:8080 \
    WA_STORE_DIALECT=sqlite3 \
    WA_STORE_DSN="file:/app/data/whatsmeow.db?_foreign_keys=on&_busy_timeout=5000"
VOLUME ["/app/data"]
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/app/wa-worker", "healthcheck"]
ENTRYPOINT ["/app/wa-worker"]
CMD ["run"]
