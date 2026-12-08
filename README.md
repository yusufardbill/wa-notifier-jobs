# wa-notifier-jobs

Worker WhatsApp untuk **NotaKilat** (ADR 0012). Satu proses Go
([whatsmeow](https://github.com/tulir/whatsmeow)) yang memegang 3 nomor
WhatsApp NotaKilat sebagai "perangkat tertaut", meneruskan setiap pesan
masuk ke NotaKilat, lalu mengirim balasannya.

**Worker ini hanya membalas.** Tidak ada perintah "kirim duluan", tidak ada
logika bisnis, tidak ada akses ke database NotaKilat.

## Arsitektur

```
 HP pelanggan / pemilik toko
        │  WhatsApp (pesan masuk)
        ▼
 ┌────────────────────────────┐        POST /internal/wa/inbound   ┌───────────────────┐
 │ wa-worker (container ini)  │ ─────────────────────────────────▶ │ NotaKilat (Flask) │
 │  • 1 client per nomor      │ ◀───────────── {"reply": "..."}    │  • peran nomor    │
 │  • antrean per chat        │                                    │  • DAFTAR/RESET   │
 │  • jeda 1–8 dtk, "mengetik"│   POST /internal/wa/status         │  • *cek*          │
 │  • heartbeat tiap 60 dtk   │   POST /internal/wa/heartbeat      │  • asisten AI     │
 │  • sesi di /app/data       │   POST /internal/wa/register       │  • Telegram admin │
 └────────────────────────────┘   (semua ditandatangani HMAC)      └───────────────────┘
        │ :8080 (internal saja)
        └─ GET /healthz · POST /admin/pair
```

- **Arah koneksi: worker → NotaKilat saja.** NotaKilat tidak pernah
  memanggil worker, jadi worker **tidak butuh webhook dan tidak butuh port
  publik**.
- **Tanda tangan:** setiap request ke NotaKilat membawa `X-NK-Timestamp` dan
  `X-NK-Signature` = HMAC-SHA256(`WA_WORKER_SECRET`, timestamp + body).
  NotaKilat menolak kalau salah atau selisih jam > 60 detik → **jam VPS harus
  sinkron (NTP)**.
- **Peran nomor** (verifikasi / assistant / cadangan) disimpan di NotaKilat,
  bukan di worker. Worker hanya tahu nomornya sendiri dan mengirim
  `to_phone` di setiap pesan.
- **Database:** worker **tidak memakai** Postgres NotaKilat. Sesi WhatsApp
  disimpan di file SQLite `/app/data/whatsmeow.db` (volume). Opsional:
  Postgres terpisah lewat `WA_STORE_DIALECT=postgres`.
- **Status nomor** disimpulkan dari event whatsmeow lalu dilaporkan ke
  NotaKilat, yang mengirim peringatan Telegram ke admin:

  | Event | Status |
  |---|---|
  | `Connected` | aman |
  | `LoggedOut` 401 | logout |
  | `LoggedOut` / `ConnectFailure` 403, 406 | diblokir |
  | `TemporaryBan`, `ConnectFailure` 402 | terbatas (sampai waktu ban habis) |
  | `NotifyAccountReachoutTimelock` aktif | terbatas |
  | `ClientOutdated`, `StreamReplaced` | terbatas (perlu tindakan Ops) |
  | Gagal kirim > 20% dalam 1 jam (min. 10) | terbatas (dihitung NotaKilat dari heartbeat) |
  | Heartbeat hilang 5 menit | peringatan "tidak memberi kabar" |

## Untuk Ops

### 1. Yang dibutuhkan

- Docker di VPS, satu container, `restart: unless-stopped`.
- Volume untuk `/app/data` (sesi WhatsApp). **Hilang volume = semua nomor
  harus dipasangkan ulang.**
- Jam VPS sinkron (NTP).
- Worker bisa menghubungi `APP_URL` (NotaKilat) dan internet (server WhatsApp).
- 3 HP dengan WhatsApp/WhatsApp Business aktif (lihat
  `docs/ops/hp-nomor-whatsapp.md` di repo NotaKilat).

### 2. Env

| Variabel | Wajib | Isi |
|---|---|---|
| `APP_URL` | Ya | URL NotaKilat yang bisa dihubungi dari container, mis. `https://notakilat.id` atau URL internal Docker. |
| `WA_WORKER_SECRET` | Ya | Sama persis dengan `WA_WORKER_SECRET` di NotaKilat. Min. 32 karakter. |
| `WA_ADMIN_TOKEN` | Disarankan | Token untuk `POST /admin/pair`. Kosong = pairing hanya dari dalam container. |
| `WA_STORE_DIALECT` / `WA_STORE_DSN` | Tidak | Default SQLite di `/app/data`. Postgres: `postgres` + `postgres://...` (database terpisah). |
| `HTTP_ADDR` | Tidak | Default `:8080`. |
| `REPLY_DELAY_MIN` / `REPLY_DELAY_MAX` | Tidak | Jeda acak sebelum membalas, detik (default 1 / 8). |
| `TYPING_PER_CHAR` / `TYPING_MIN` / `TYPING_MAX` | Tidak | Lama "mengetik", detik (default 0.04 / 1 / 5). |
| `HEARTBEAT_SECONDS` | Tidak | Default 60. |
| `INBOUND_TIMEOUT` | Tidak | Detik menunggu balasan NotaKilat (default 30, cukup untuk AI). |
| `LOG_LEVEL` | Tidak | `INFO` (default) atau `DEBUG`. |
| `DEVICE_NAME` | Tidak | Nama di HP > Perangkat tertaut (default `NotaKilat`). |

Contoh lengkap: `.env.example`. Contoh compose: `docker-compose.example.yml`.

### 3. Port dan webhook

- **Tidak ada webhook.** Tidak perlu mendaftarkan URL apa pun di mana pun.
- **Port 8080, internal saja** (bind ke `127.0.0.1` atau jaringan Docker):
  - `GET /healthz`: dipakai `HEALTHCHECK` Docker. Berisi daftar nomor dan
    status koneksinya.
  - `POST /admin/pair`: memasangkan nomor baru (lihat langkah 5).

### 4. Deploy

```bash
git clone git@github.com:yusufardbill/wa-notifier-jobs.git && cd wa-notifier-jobs
cp .env.example .env            # isi APP_URL, WA_WORKER_SECRET, WA_ADMIN_TOKEN
docker build -t wa-worker --build-arg VERSION=$(git rev-parse --short HEAD) .
docker run -d --name wa-worker --restart unless-stopped --env-file .env \
  -v wa-data:/app/data -p 127.0.0.1:8080:8080 wa-worker
docker logs -f wa-worker        # harus muncul "siap"
```

Atau `docker compose -f docker-compose.example.yml up -d`.

Urutan dengan NotaKilat: deploy NotaKilat dulu (migrasi
`flask db upgrade` + `WA_WORKER_SECRET` terisi), lalu worker.

### 5. Pairing nomor pertama kali (tanpa layar QR)

Untuk **setiap** dari 3 nomor:

```bash
docker exec -it wa-worker /app/wa-worker pair 0812xxxxxxxx
#   KODE: ABCD-EFGH
```

Di HP nomor itu: **WhatsApp → Perangkat tertaut → Tautkan perangkat →
Tautkan dengan nomor telepon saja**, lalu masukkan kodenya (berlaku ±3 menit).
Log worker menampilkan `nomor tertaut`, dan NotaKilat mencatat nomor itu
sebagai **cadangan/siaga** (admin juga dapat pesan Telegram).

**Pilihan QR** (kalau lebih suka scan):

```bash
docker exec -it wa-worker /app/wa-worker pair      # tanpa nomor
docker logs -f wa-worker                           # QR muncul di log, scan dari HP
```

Satu pairing pada satu waktu. Kalau gagal/kedaluwarsa, jalankan ulang.

### 6. Beri peran (di NotaKilat, bukan di worker)

Setelah ketiga nomor tertaut, admin menetapkan peran lewat bot Telegram:

```
/nomor                                  → lihat semua nomor
/pindah 0812xxxx verifikasi             → balas: ya
/pindah 0813xxxx assistant              → balas: ya
```

Nomor ketiga tetap `cadangan`. Atau lewat CLI NotaKilat:
`flask wa-number promote 0812xxxx verifikasi`.

### 7. Operasional harian

| Kejadian | Tindakan |
|---|---|
| Telegram: nomor **TERBATAS/DIBLOKIR** (verifikasi/assistant) | `/pindah <nomor cadangan> <peran>` lalu `ya`. Target ≤ 30 menit. Siapkan nomor cadangan baru. |
| Telegram: nomor **LOGOUT** | Pasangkan ulang: `docker exec -it wa-worker /app/wa-worker pair <nomor>`, lalu beri peran lagi kalau perlu. |
| Telegram: **tidak memberi kabar** | `docker ps` / `docker logs wa-worker`. Container mati → `docker start wa-worker`. |
| `ClientOutdated` | Update whatsmeow (`go get go.mau.fi/whatsmeow@latest && go mod tidy`), build, deploy ulang. |
| `StreamReplaced` | Ada 2 worker memakai volume/sesi yang sama. Matikan yang lain. |
| Update worker | `docker build` lalu ganti container **dengan volume yang sama**. Sesi tetap. |

**Jangan:** menjalankan 2 container dengan volume yang sama; menghapus
volume `wa-data`; membuka port 8080 ke internet.

### 8. Backup

`/app/data/whatsmeow.db` berisi kunci sesi. Backup boleh (stop container
dulu supaya konsisten), tapi **simpan rahasia**: siapa pun yang memegang
file ini bisa mengirim pesan sebagai nomor NotaKilat. Tanpa backup, kalau
volume hilang cukup pasangkan ulang ketiga nomor.

## Development

```bash
go test ./...
go vet ./...
APP_URL=http://127.0.0.1:5001 WA_WORKER_SECRET=dev-secret \
WA_STORE_DSN="file:./data/wa.db?_foreign_keys=on" go run . run
go run . pair 0812xxxxxxxx        # dari terminal lain
```

Butuh Go sesuai `go.mod` dan CGO (go-sqlite3).

Struktur:

- `main.go`: perintah `run`, `pair`, `healthcheck`, `version`.
- `internal/worker`: koneksi per nomor, filter pesan, pemetaan status, jeda
  balasan, heartbeat, pairing.
- `internal/flask`: klien API internal NotaKilat (HMAC, retry).
- `internal/httpapi`: `/healthz`, `/admin/pair`.
