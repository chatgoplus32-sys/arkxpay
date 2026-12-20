# Backend ARKXPAY

Server HTTP Go (standard library saja) yang membuat dashboard ARKXPAY live:
auth merchant, QRIS Saya, transaksi API, deteksi mutasi/listener, webhook
bertanda tangan, API key, saldo kredit, langganan, dan penautan detektor
Go Merchant / Shopee memakai library ARKXPAY.

> ⚠️ **SDK tidak resmi.** Penautan detektor memakai API merchant tidak resmi
> Shopee/GoPay. Gunakan hanya akun merchant milik sendiri; sesi atau akun
> dapat dibatasi penyedia. **Provider GoPay belum teruji ke API live GoBiz**
> — error provider diteruskan apa adanya oleh endpoint detektor.

## Menjalankan

```bash
ARKXPAY_ADDR=:8080 \
ARKXPAY_DATA_DIR=./data \
ARKXPAY_BASE_URL=https://pay.example.com \
ARKXPAY_ADMIN_TOKEN=token-admin-rahasia \
ARKXPAY_CORS_ORIGINS=https://dashboard.example.com \
go run ./cmd/server
# atau: go build -o arkxpay-server ./cmd/server && ./arkxpay-server
```

Untuk pengembangan lokal: `ARKXPAY_DEV_MODE=1` mengizinkan webhook ke
localhost dan top up manual tanpa admin token. **Jangan pakai di produksi.**

| Env | Default | Keterangan |
|---|---|---|
| `ARKXPAY_ADDR` | `:8080` | alamat listen |
| `ARKXPAY_DATA_DIR` | `./data` | direktori data (DB JSON + kunci enkripsi, 0600/0700) |
| `ARKXPAY_BASE_URL` | dari Host | basis `checkout_url`/`qr_image_url` |
| `ARKXPAY_FEE` | `100` | biaya per transaksi (rupiah) dari saldo kredit |
| `ARKXPAY_ADMIN_TOKEN` | — | wajib untuk top up manual di luar dev mode |
| `ARKXPAY_ENCRYPTION_KEY` | file di data dir | kunci AES-256-GCM sesi detektor (hex/base64/passphrase) |
| `ARKXPAY_CORS_ORIGINS` | semua (dev) | daftar origin dashboard, pisah koma |
| `ARKXPAY_DETECTOR_POLL_SECONDS` | `15` | interval polling feed detektor; `0` = mati |
| `ARKXPAY_DEV_MODE` | `0` | mode pengembangan |

Persistensi: satu file `arkxpay-db.json` ditulis atomik di direktori data.
Cukup untuk satu proses; untuk multi-instance perlu diganti SQL.

## Model biaya

Dana pembeli masuk **langsung ke merchant** (QRIS milik merchant), tidak
singgah di ARKXPAY. Biaya per transaksi (default Rp100) **ditahan** dari
saldo kredit saat order dibuat, menjadi final saat PAID, dan **dikembalikan**
bila transaksi kedaluwarsa/dibatalkan. Selama langganan aktif biaya Rp0.
Top up saat ini **manual oleh admin** (belum ada pembayaran top up otomatis).

## Endpoint

Auth dashboard: cookie `arkxpay_session` (HttpOnly) atau `Authorization: Bearer <token>`.
Auth integrasi: header `X-API-Key`. Listener: header `X-Device-Token`.

### Auth & dashboard
| Method | Path | Keterangan |
|---|---|---|
| POST | `/api/auth/register` | `{name, business_name, email, password}` → user + token |
| POST | `/api/auth/login` | `{email, password}` |
| POST | `/api/auth/logout` | |
| GET/PATCH | `/api/auth/me` | profil toko |
| GET | `/api/dashboard/summary` | statistik, checklist integrasi, kesehatan, peringatan |

### QRIS Saya
| Method | Path | Keterangan |
|---|---|---|
| GET/POST | `/api/qris` | daftar / tambah `{name, payload, mode: dynamic\|static, is_default}` (CRC divalidasi) |
| GET/PATCH/DELETE | `/api/qris/{id}` | |

### Transaksi
| Method | Path | Auth | Keterangan |
|---|---|---|---|
| POST | `/api/v1/transactions` | API key | `{amount, order_id, customer_name?, description?, webhook_url?, expired_minutes?}` |
| GET | `/api/v1/transactions/{id}` | API key | status |
| GET | `/api/v1/transactions/by-order/{order_id}` | API key | status per order |
| GET | `/api/v1/transactions?status=&q=` | API key | daftar |
| GET/POST | `/api/transactions` | sesi | daftar / buat (dashboard, termasuk transaksi uji) |
| GET | `/api/transactions/export.csv` | sesi | ekspor CSV |
| POST | `/api/transactions/{id}/cancel` | sesi | batalkan PENDING (biaya kembali) |
| POST | `/api/transactions/{id}/resend-webhook` | sesi | kirim ulang webhook |
| GET | `/pay/{id}` | publik | halaman checkout pembeli (JSON bila `Accept: application/json`) |
| GET | `/pay/{id}/qr.png` | publik | gambar QR |

Batas: `amount` Rp1.000–Rp10.000.000, `expired_minutes` 5–1440 (default 30),
`order_id` maks 64 karakter dan unik per merchant, rate limit 60/menit/API key.
Respons transaksi berisi `id, order_id, amount, unique_code, total_amount,
status (PENDING|PAID|EXPIRED|FAILED), qr_string, qr_image_url, checkout_url,
expired_at`. Mode `dynamic`: QR nominal terkunci sebesar `total_amount`.
Mode `static`: QR statis, pembeli memasukkan `total_amount` persis.

### Deteksi pembayaran
| Method | Path | Auth | Keterangan |
|---|---|---|---|
| POST | `/api/v1/mutations` | token perangkat | `{amount, sender?, source?, external_id?}` → dicocokkan ke PENDING |
| GET | `/api/mutations` | sesi | mutasi masuk + hasil pencocokan |
| GET | `/api/listener/token` | sesi | status token perangkat (tersamar) |
| POST | `/api/listener/token/rotate` | sesi | token baru (tampil sekali) |
| GET | `/api/detectors` | sesi | status detektor Go Merchant/Shopee |
| POST | `/api/detectors/{gopay\|shopee}/otp` | sesi | `{phone, password?}` kirim OTP |
| POST | `/api/detectors/{provider}/verify` | sesi | `{otp, merchant_id?, store_id?}` tautkan |
| POST | `/api/detectors/{provider}/sync` | sesi | polling feed sekarang |
| DELETE | `/api/detectors/{provider}` | sesi | putuskan tautan |

Sesi provider disimpan **terenkripsi AES-256-GCM** dan tidak pernah
dikembalikan lewat API. Feed provider dipolling berkala dan dicocokkan lewat
jalur mutasi yang sama dengan listener.

### API key, webhook, saldo
| Method | Path | Keterangan |
|---|---|---|
| GET/POST | `/api/api-keys` | daftar (prefix saja) / generate (tampil sekali, disimpan hash SHA-256) |
| DELETE | `/api/api-keys/{id}` | cabut |
| GET/PUT | `/api/webhook` | konfigurasi URL (proteksi SSRF: IP privat ditolak di luar dev) |
| POST | `/api/webhook/test` | tes ping |
| POST | `/api/webhook/rotate-secret` / `reveal-secret` | secret HMAC |
| GET | `/api/webhook/logs` | log pengiriman |
| GET | `/api/balance` | saldo + riwayat |
| POST | `/api/balance/topup` | manual admin (`X-Admin-Token`), min Rp5.000 |
| GET/POST | `/api/subscription` | paket / beli-perpanjang dari saldo (tanpa auto-renew) |

## Webhook

Dikirim saat `transaction.paid` / `transaction.expired` / `transaction.failed`
dan `webhook.test`, retry 5× backoff eksponensial, timeout 10 detik.

Header: `X-ARKXPAY-Event`, `X-ARKXPAY-Timestamp`,
`X-ARKXPAY-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>`.

Verifikasi di Go: `server.VerifyWebhookSignature(secret, header, body, time.Now())`.

## Contoh curl

```bash
B=http://localhost:8080
# Daftar + simpan token
TOKEN=$(curl -s $B/api/auth/register -H 'Content-Type: application/json' \
  -d '{"name":"Citra","business_name":"Toko","email":"a@b.id","password":"password-kuat"}' | jq -r .token)
# Hubungkan QRIS statis
curl -s $B/api/qris -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"Utama","payload":"000201010211...","mode":"dynamic"}'
# Top up (dev mode) + API key
curl -s $B/api/balance/topup -H "Authorization: Bearer $TOKEN" -d '{"amount":50000}'
KEY=$(curl -s $B/api/api-keys -H "Authorization: Bearer $TOKEN" -d '{"name":"web"}' | jq -r .key)
# Buat transaksi
curl -s $B/api/v1/transactions -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"amount":10000,"order_id":"order-1","expired_minutes":30}'
```

## Batasan yang jujur

- Top up masih manual/admin; belum ada pembayaran top up otomatis.
- Aplikasi listener Android belum ada; endpoint mutasinya sudah siap.
- Provider GoPay belum teruji live; Shopee memakai API tidak resmi.
- Persistensi file JSON satu proses; belum ada email verifikasi/reset password,
  2FA, multi-user, atau multi-toko.
- Proteksi SSRF webhook memvalidasi resolusi DNS saat simpan/kirim; DNS
  rebinding masih mungkin — gunakan egress proxy di produksi.
