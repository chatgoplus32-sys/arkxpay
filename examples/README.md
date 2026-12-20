# Contoh pemakaian ARKXPAY

> ⚠️ **SDK tidak resmi.** ARKXPAY tidak berafiliasi dengan Shopee, GoPay, atau
> Gojek. Gunakan hanya akun merchant milik sendiri; pemakaian bisa berujung
> pembatasan akun oleh Shopee/GoPay. File sesi berisi token — jangan commit,
> jangan bagikan.

## qris-dynamic (offline, tanpa login)

Mengubah QRIS statis menjadi QRIS dinamis bernominal. Tanpa jaringan, aman
dicoba sekarang:

```bash
go run ./examples/qris-dynamic
go run ./examples/qris-dynamic -amount 25000
ARKXPAY_STATIC_QRIS="000201..." go run ./examples/qris-dynamic -amount 25000
```

Tanpa `ARKXPAY_STATIC_QRIS`, contoh memakai payload sintetis (bukan QRIS
merchant sungguhan).

## shopee-basic (provider Shopee)

Alur lengkap: restore sesi dari file bila ada, login OTP interaktif bila
belum, bind QRIS statis, buat pembayaran bernominal unik, dengarkan callback
lunas/kedaluwarsa/error, sesi disimpan dengan izin `0600`.

```bash
ARKXPAY_STATIC_QRIS="000201..." go run ./examples/shopee-basic 081234567890
```

Env:

| Env | Keterangan |
| --- | --- |
| `ARKXPAY_PHONE` | Nomor HP merchant (atau argumen pertama) |
| `ARKXPAY_STATIC_QRIS` | Payload QRIS statis merchant (wajib) |
| `ARKXPAY_SESSION_FILE` | File sesi (default `arkxpay-session.json`) |
| `ARKXPAY_AMOUNT` | Nominal dasar (default `10000`) |

OTP dibaca dari stdin saat program berjalan; jangan pernah menulis OTP atau
token ke kode/repo.

## gopay-basic (merchant GoPay/GoBiz dari Gojek)

Alur setara untuk merchant GoBiz: login OTP GoID interaktif, ambil profil
merchant dan QRIS statis outlet, buat pembayaran, callback lunas, sesi
disimpan `0600`.

```bash
go run ./examples/gopay-basic 081234567890
```

Env: `ARKXPAY_PHONE`, `ARKXPAY_SESSION_FILE`
(default `arkxpay-gopay-session.json`), `ARKXPAY_AMOUNT`.

> 🚧 **Provider GoPay masih dalam pengembangan dan belum teruji ke API live
> GoBiz.** Facade `gopay.NewProvider` belum ada, jadi contoh ini merakit
> client yang tersedia (`AuthClient`, `TokenManager`, `MerchantClient`,
> `TransactionFeed`) secara manual. Anggap sebagai titik awal, bukan jalur
> produksi.
