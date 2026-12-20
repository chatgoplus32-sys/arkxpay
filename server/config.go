// Package server adalah backend HTTP ARKXPAY: auth merchant, QRIS Saya,
// transaksi API, deteksi mutasi/listener, webhook, API key, saldo kredit,
// langganan, penautan detektor Go Merchant/Shopee, dan API dashboard.
//
// Hanya memakai standard library Go (plus package library ARKXPAY sendiri).
// Persistensi berupa satu file JSON yang ditulis atomik di direktori data.
//
// ⚠️ SDK tidak resmi: penautan detektor memakai API merchant tidak resmi
// Shopee/GoPay. Gunakan hanya akun merchant milik sendiri; risikonya sesi
// atau akun dapat dibatasi penyedia. Provider GoPay belum teruji live.
package server

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config mengonfigurasi server. Nilai nol memakai default yang masuk akal.
type Config struct {
	Addr                 string   // default ":8080"
	DataDir              string   // default "./data"
	BaseURL              string   // untuk checkout_url; kosong = relatif dari Host request
	Fee                  int64    // biaya per transaksi dari saldo kredit; default 100
	DevMode              bool     // izinkan webhook ke IP privat + top up manual tanpa admin token
	AdminToken           string   // untuk top up manual; kosong = top up hanya di DevMode
	EncryptionKey        string   // kunci enkripsi sesi detektor (hex/base64/passphrase)
	CORSOrigins          []string // kosong = pantulkan semua origin (dev); isi di produksi
	AllowPrivateWebhook  bool
	MaxUniqueCode        int64            // default 999
	RateLimitPerMinute   int              // per API key; default 60
	WebhookAttempts      int              // default 5
	WebhookBackoff       time.Duration    // default 2s, digandakan tiap retry
	WebhookTimeout       time.Duration    // default 10s
	DetectorPollInterval time.Duration    // 0 = matikan polling otomatis; default 15s bila <0 tidak dipakai
	SessionTTL           time.Duration    // default 7 hari
	Now                  func() time.Time // untuk test
}

func (c *Config) applyDefaults() {
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	if c.DataDir == "" {
		c.DataDir = "./data"
	}
	if c.Fee == 0 {
		c.Fee = 100
	}
	if c.MaxUniqueCode <= 0 {
		c.MaxUniqueCode = 999
	}
	if c.RateLimitPerMinute <= 0 {
		c.RateLimitPerMinute = 60
	}
	if c.WebhookAttempts <= 0 {
		c.WebhookAttempts = 5
	}
	if c.WebhookBackoff <= 0 {
		c.WebhookBackoff = 2 * time.Second
	}
	if c.WebhookTimeout <= 0 {
		c.WebhookTimeout = 10 * time.Second
	}
	if c.SessionTTL <= 0 {
		c.SessionTTL = 7 * 24 * time.Hour
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.DevMode {
		c.AllowPrivateWebhook = true
	}
}

// ConfigFromEnv membaca konfigurasi dari environment:
//
//	ARKXPAY_ADDR, ARKXPAY_DATA_DIR, ARKXPAY_BASE_URL, ARKXPAY_FEE,
//	ARKXPAY_DEV_MODE, ARKXPAY_ADMIN_TOKEN, ARKXPAY_ENCRYPTION_KEY,
//	ARKXPAY_CORS_ORIGINS (pisah koma), ARKXPAY_DETECTOR_POLL_SECONDS
func ConfigFromEnv() Config {
	cfg := Config{
		Addr:          envOr("ARKXPAY_ADDR", ":8080"),
		DataDir:       envOr("ARKXPAY_DATA_DIR", "./data"),
		BaseURL:       strings.TrimRight(os.Getenv("ARKXPAY_BASE_URL"), "/"),
		DevMode:       envBool("ARKXPAY_DEV_MODE"),
		AdminToken:    os.Getenv("ARKXPAY_ADMIN_TOKEN"),
		EncryptionKey: os.Getenv("ARKXPAY_ENCRYPTION_KEY"),
	}
	if v := os.Getenv("ARKXPAY_FEE"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.Fee = n
		}
	}
	if v := os.Getenv("ARKXPAY_CORS_ORIGINS"); v != "" {
		for _, o := range strings.Split(v, ",") {
			if o = strings.TrimSpace(o); o != "" {
				cfg.CORSOrigins = append(cfg.CORSOrigins, o)
			}
		}
	}
	cfg.DetectorPollInterval = 15 * time.Second
	if v := os.Getenv("ARKXPAY_DETECTOR_POLL_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.DetectorPollInterval = time.Duration(n) * time.Second
		}
	}
	return cfg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// SubscriptionPlans: durasi bulan -> harga rupiah (model contoh, ubah sesuai
// keputusan bisnis). Selama langganan aktif biaya per transaksi Rp0.
var SubscriptionPlans = map[int]int64{
	1: 10000,
	2: 20000,
	3: 30000,
	5: 40000,
}
