# Recon QRISGate (publik, clean-room) — 2026-12-20

Sumber publik: qrisgate.web.id (/ , /docs, /simulator, /integrations, /register, /login, /terms).
/dashboard mengalihkan ke /login; dashboard live tidak terlihat tanpa akun.
Pola fungsi/UX saja, bukan salinan kode/aset/teks/visual.

## Pola yang diadopsi ARKXPAY
- Sidebar berkelompok: Utama (Ringkasan, QRIS Saya, Simulator, Panduan), Deteksi Pembayaran (per penyedia/listener), Transaksi (Transaksi, Mutasi Masuk), API & Webhook, Saldo/Langganan, Pengaturan.
- Header persisten: nama toko + badge aktif, saldo kredit + Top Up, status detektor.
- Kartu statistik: volume hari ini/total, menunggu pembayaran, tingkat keberhasilan, PAID hari ini, biaya, saldo.
- Checklist onboarding: hubungkan QRIS -> aktifkan detektor -> buat API key -> atur webhook -> transaksi uji.
- Panel kesehatan per komponen (akun, QRIS, detektor, webhook) + aksi perbaikan.
- Tabel transaksi: filter chip status, pencarian, ekspor CSV, kolom nominal pokok/kode unik/total/status/waktu/aksi, detail mutasi+webhook log+kirim ulang.
- Checkout pembeli: total besar, rincian kode unik, QR besar, sisa waktu, peringatan nominal persis.
- API key & webhook satu halaman: generate tampil-sekali, rotasi, tes ping, secret HMAC, log pengiriman.
- Simulator publik sebelum daftar; dana langsung ke merchant, biaya dari saldo kredit.

## Referensi model bisnis publik QRISGate (bukan janji ARKXPAY)
- Rp100/transaksi berhasil dari saldo kredit, top up mulai Rp5.000, MDR tambahan 0%.
- Langganan Rp10rb/1bln s.d. Rp40rb/5bln, biaya per transaksi Rp0 selama aktif.
- Batas docs: amount Rp1.000-Rp10.000.000, expiry 5-1440 menit, rate limit 60/menit/API key, webhook HMAC-SHA256 retry 5x.

## Belum terlihat tanpa login
Dashboard live, alur hubungkan QRIS, pairing detektor, top up, detail transaksi/mutasi/log webhook, pengaturan akun, checkout live.

## Pemetaan dashboard live (akun Citra, login sendiri, 2026-12-20)
Hanya membaca struktur; tidak mengubah data. Akun masih awal: QRIS belum dikonfigurasi, detektor belum aktif, belum ada transaksi.
- Nav: UTAMA (Dashboard, QRIS Saya, Simulasi, Panduan Integrasi); DETEKSI PEMBAYARAN (GoPay Merchant, Shopee Partner, BCA Merchant, LinkAja, BRI Merchant, Mandiri Merchant, Aplikasi Listener); TRANSAKSI (Transaksi, Mutasi Masuk); API & Webhook, Langganan, Pengaturan. Kaki drawer: identitas toko, badge paket, Referensi Bank/Integrasi/Dokumentasi, Keluar.
- Header: chip saldo biaya + Top Up, Hubungi kami, banner peringatan persisten (saldo rendah, QRIS belum dikonfigurasi) + CTA perbaikan.
- Ringkasan: Segarkan; 4 kartu (Volume Hari Ini, Volume Keseluruhan, Menunggu Pembayaran, Tingkat Keberhasilan); checklist integrasi x/4 (unggah QRIS statis -> detektor/listener -> API key -> webhook+uji); Riwayat saldo (biaya flat dipotong saldo, ditahan saat order dibuat, kembali bila kedaluwarsa).
- QRIS Saya: daftar QRIS terdaftar; tambah via unggah gambar (pratinjau) atau tempel payload EMVCo; Mode QR dua kartu radio Dinamis vs Statis+Kode Unik; pratinjau merchant/QR/payload salin/unduh.
- Detektor per provider: badge status, penjelasan+batasan, formulir koneksi spesifik (GoPay: nomor merchant+OTP), peringatan keamanan; Shopee ada aplikasi pendamping.
- Aplikasi Listener: unduh APK, langkah izin notifikasi, token perangkat tersamar tampil/salin, chip aplikasi dipantau.
- Transaksi: Buat Transaksi Uji, Ekspor CSV, filter Semua/Pending/Paid/Expired, cari ID/order, kolom pokok/kode unik/total/status/waktu/detail&webhook.
- Mutasi Masuk: nominal/pengirim/sumber/waktu/transaksi tertaut.
- API & Webhook: tabel key (nama/prefix/device token/terakhir dipakai/cabut), kunci tampil sekali; webhook URL+Simpan+Tes Ping, secret tersamar tampil/salin/roll, HMAC-SHA256.
- Langganan: status paket+sisa masa+perpanjang, grid durasi+harga+hemat+badge terlaris, bayar QRIS tanpa auto-renew. Saldo via chip header + riwayat di ringkasan.
- Pengaturan: 4 kartu status (Akun, QRIS Static, Listener Mutasi, Signed Webhook), profil toko.
Belum terlihat: data terisi, detail transaksi, log webhook, detektor aktif, dialog top up, desktop.
