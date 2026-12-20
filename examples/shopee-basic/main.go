// Command shopee-basic adalah contoh alur lengkap ARKXPAY dengan provider
// Shopee: restore sesi bila ada, login OTP interaktif bila belum, bind QRIS
// statis, buat pembayaran, lalu dengarkan callback lunas/kedaluwarsa/error.
//
// SDK tidak resmi: gunakan hanya akun merchant milik sendiri.
//
// Env:
//
//	ARKXPAY_PHONE         nomor HP merchant (atau argumen pertama)
//	ARKXPAY_STATIC_QRIS   payload QRIS statis merchant
//	ARKXPAY_SESSION_FILE  file sesi (default: arkxpay-session.json)
//	ARKXPAY_AMOUNT        nominal dasar (default: 10000)
//
// Jalankan:
//
//	ARKXPAY_STATIC_QRIS="000201..." go run ./examples/shopee-basic 081234567890
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chatgoplus32-sys/arkxpay/core"
	"github.com/chatgoplus32-sys/arkxpay/payment"
	"github.com/chatgoplus32-sys/arkxpay/shopee"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	sessionFile := envOr("ARKXPAY_SESSION_FILE", "arkxpay-session.json")
	staticQris := os.Getenv("ARKXPAY_STATIC_QRIS")
	if staticQris == "" {
		return fmt.Errorf("ARKXPAY_STATIC_QRIS belum diset (payload QRIS statis merchant)")
	}
	amount, err := strconv.ParseInt(envOr("ARKXPAY_AMOUNT", "10000"), 10, 64)
	if err != nil {
		return fmt.Errorf("ARKXPAY_AMOUNT tidak valid: %w", err)
	}

	// 1. Restore sesi dari file bila ada.
	var restored *shopee.Session
	if data, err := os.ReadFile(sessionFile); err == nil {
		var s shopee.Session
		if err := json.Unmarshal(data, &s); err == nil {
			restored = &s
		}
	}

	saveSession := func(s shopee.Session) error {
		data, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(sessionFile, data, 0o600)
	}

	provider := shopee.NewProvider(shopee.ProviderConfig{
		DeviceReport:     shopee.DeviceRiskBlob,
		Session:          restored,
		OnSessionUpdated: saveSession,
	})

	// 2. Login OTP interaktif bila sesi belum valid.
	reader := bufio.NewReader(os.Stdin)
	if provider.Authenticated() {
		fmt.Println("sesi ter-restore:", provider.ExportSession().Merchant.Name)
	} else {
		phone := os.Getenv("ARKXPAY_PHONE")
		if len(os.Args) > 1 {
			phone = os.Args[1]
		}
		if phone == "" {
			return fmt.Errorf("nomor HP merchant belum diset (argumen pertama atau ARKXPAY_PHONE)")
		}
		challenge, err := provider.RequestOtp(ctx, phone, shopee.OtpRequestOptions{})
		if err != nil {
			return fmt.Errorf("minta OTP: %w", err)
		}
		fmt.Printf("OTP terkirim (channel %d). Masukkan OTP: ", challenge.Channel)
		otp, _ := reader.ReadString('\n')
		outcome, err := provider.LoginWithOtp(ctx, shopee.LoginWithOtpInput{
			Challenge: *challenge,
			OTP:       strings.TrimSpace(otp),
		})
		if err != nil {
			return fmt.Errorf("login OTP: %w", err)
		}
		if outcome.Status != shopee.LoginComplete || outcome.Session == nil {
			return fmt.Errorf("login belum selesai, status: %s (perlu pilih merchant/store)", outcome.Status)
		}
		fmt.Println("login berhasil:", outcome.Session.Merchant.Name)
		if err := saveSession(*outcome.Session); err != nil {
			return fmt.Errorf("simpan sesi: %w", err)
		}
	}

	// 3. Bind QRIS statis.
	if err := provider.SetStaticQris(staticQris); err != nil {
		return fmt.Errorf("bind QRIS statis: %w", err)
	}

	// 4. Buat pembayaran bernominal unik.
	svc, err := provider.Payments()
	if err != nil {
		return fmt.Errorf("payment service: %w", err)
	}
	svc.OnPaid(func(p core.Payment) {
		fmt.Printf("✓ LUNAS %s (ref %s) — Rp%d\n", p.ID, p.Reference, p.UniqueAmount)
	})
	svc.OnExpired(func(p core.Payment) {
		fmt.Printf("✗ KEDALUWARSA %s (ref %s)\n", p.ID, p.Reference)
	})
	svc.OnError(func(err error) {
		if core.IsErrorCode(err, core.CodeAuthRequired) {
			fmt.Println("sesi kedaluwarsa — login ulang dengan OTP")
			return
		}
		fmt.Println("error polling:", err)
	})

	reference := "order-" + strconv.FormatInt(time.Now().Unix(), 10)
	p, err := svc.CreatePayment(ctx, payment.CreatePaymentInput{
		Amount:    amount,
		Reference: reference,
	})
	if err != nil {
		return fmt.Errorf("buat pembayaran: %w", err)
	}
	fmt.Printf("pembayaran %s (ref %s)\n", p.ID, p.Reference)
	fmt.Printf("nominal unik: Rp%d (dasar Rp%d)\n", p.UniqueAmount, p.BaseAmount)
	fmt.Println("QR string:")
	fmt.Println(p.QRString)
	fmt.Println("kedaluwarsa:", p.ExpiresAt.Format(time.RFC3339))

	// 5. Pantau feed transaksi sampai Ctrl+C.
	svc.Start()
	defer svc.Stop()
	fmt.Println("memantau pembayaran… tekan Ctrl+C untuk berhenti")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
