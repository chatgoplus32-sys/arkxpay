# ARKXPAY — Recon (dari PayGateMe, dokumentasi publik)

Tanggal: 2026-12-20
Sumber: https://github.com/hirotomasato/paygateme (README publik, MIT)
Catatan: clean-room — meniru fungsi & alur, bukan menyalin kode/aset. PayGateMe adalah SDK tidak resmi hasil reverse-engineering; ARKXPAY hanya untuk akun merchant milik sendiri.

## Core loop
Merchant login (OTP) -> buat pembayaran (nominal + referensi) -> sistem memberi QRIS dinamis dengan nominal unik -> pembeli bayar -> feed transaksi dipantau -> pembayaran cocok terdeteksi LUNAS -> callback/webhook ke merchant.

## Fitur inti (must)
- Login OTP merchant (Shopee; GoPay masih in-dev di aslinya)
- Sesi persisten + deteksi kedaluwarsa (satu kode error auth)
- QRIS statis -> dinamis (injeksi nominal EMVCo tag 54 + CRC16)
- Alokasi nominal unik per pembayaran
- Pencocokan settlement dari feed transaksi (polling)
- Callback lunas / kedaluwarsa / error
- Batas waktu pembayaran (expiry)

## Komponen
- core: tipe domain, error, scope pembayaran
- provider shopee / gopay
- payment: allocator nominal unik, matcher, service orchestrator
- qris: parser EMVCo, CRC16
- cmd: CLI login OTP, TUI test harness

## Model data (inferensi)
- Merchant (id, nama, provider)
- Session (token/cookie, expiry)
- Payment (id, reference, amount, unique_amount, qr_string, status pending|paid|expired, transaction, expires_at)
- Transaction (id, amount, waktu, provider)

## Di luar cakupan / risiko
- Afiliasi resmi Shopee/GoPay: tidak ada; risiko pembatasan akun merchant
- Provider GoPay belum teruji ke API live di aslinya
- Lisensi payment gateway resmi (BI) bila dijual ke pihak ketiga

## Ukuran
M-L: inti QRIS dinamis + matcher kecil; yang berat & rapuh adalah integrasi provider tidak resmi (OTP, sesi, feed) dan pemeliharaannya saat API berubah.

## Hasil build 2026-12-20

ARKXPAY dibangun sebagai adaptasi/fork MIT dari hirotomasato/paygateme (commit sumber 5fa8e7d), direbrand menyeluruh: module `github.com/chatgoplus32-sys/arkxpay`, atribusi & copyright asli dipertahankan di LICENSE dan README. Logika provider Shopee/GoPay tidak diubah. Directive `replace` lokal milik penulis asli di go.mod dihapus.

Verifikasi dengan Go 1.27.5 (dipasang di ~/workspace/go):
- `go build ./...` OK
- `go vet ./...` OK
- `go test ./...` OK — payment, qris, shopee, utils lolos (34 fungsi test); cmd/login, core, gopay tanpa test.

Catatan: `cmd/tui` disebut di README sumber tetapi tidak ada di repo; provider GoPay belum teruji ke API live. Belum diuji login OTP (butuh akun merchant Citra) dan belum di-push ke GitHub.
