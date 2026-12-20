// Command gopay-basic adalah contoh alur ARKXPAY dengan merchant
// GoPay/GoBiz (Gojek): login OTP GoID interaktif, ambil profil merchant dan
// QRIS statis outlet, buat pembayaran, lalu dengarkan callback lunas.
//
// ⚠️ Provider GoPay masih dalam pengembangan dan BELUM teruji ke API live
// GoBiz. SDK tidak resmi: gunakan hanya akun merchant milik sendiri.
//
// Env:
//
//	ARKXPAY_PHONE         nomor HP merchant (atau argumen pertama)
//	ARKXPAY_SESSION_FILE  file sesi (default: arkxpay-gopay-session.json)
//	ARKXPAY_AMOUNT        nominal dasar (default: 10000)
//
// Jalankan:
//
//	go run ./examples/gopay-basic 081234567890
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
	"github.com/chatgoplus32-sys/arkxpay/gopay"
	"github.com/chatgoplus32-sys/arkxpay/payment"
	"github.com/chatgoplus32-sys/arkxpay/utils"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	sessionFile := envOr("ARKXPAY_SESSION_FILE", "arkxpay-gopay-session.json")
	amount, err := strconv.ParseInt(envOr("ARKXPAY_AMOUNT", "10000"), 10, 64)
	if err != nil {
		return fmt.Errorf("ARKXPAY_AMOUNT tidak valid: %w", err)
	}

	saveSession := func(s gopay.SessionState) error {
		data, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(sessionFile, data, 0o600)
	}

	// 1. Restore sesi bila ada; kalau belum, login OTP interaktif di bawah.
	var session *gopay.SessionState
	if data, err := os.ReadFile(sessionFile); err == nil {
		var s gopay.SessionState
		if err := json.Unmarshal(data, &s); err == nil && s.Tokens.AccessToken != "" {
			session = &s
			fmt.Println("sesi ter-restore dari", sessionFile)
		}
	}
	provider := gopay.NewProvider(gopay.ProviderConfig{
		Session:          session,
		OnTokenRefreshed: saveSession,
		Logger:           utils.NewConsoleLogger(utils.LevelInfo),
	})

	if !provider.Authenticated() {
		phone := os.Getenv("ARKXPAY_PHONE")
		if len(os.Args) > 1 {
			phone = os.Args[1]
		}
		if phone == "" {
			return fmt.Errorf("nomor HP merchant belum diset (argumen pertama atau ARKXPAY_PHONE)")
		}
		res, err := provider.RequestOTP(ctx, phone, "62")
		if err != nil {
			return fmt.Errorf("minta OTP GoID: %w", err)
		}
		fmt.Print("OTP terkirim. Masukkan OTP: ")
		otp, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if _, err := provider.VerifyOTP(ctx, strings.TrimSpace(otp), res.OTPToken); err != nil {
			return fmt.Errorf("verifikasi OTP: %w", err)
		}
		if err := saveSession(provider.ExportSession()); err != nil {
			return fmt.Errorf("simpan sesi: %w", err)
		}
		fmt.Println("login GoID berhasil, sesi tersimpan")
	}

	// 2. Profil merchant + QRIS statis outlet (terikat otomatis).
	profile, err := provider.GetMerchantProfile(ctx)
	if err != nil {
		return fmt.Errorf("ambil profil merchant: %w", err)
	}
	fmt.Println("merchant:", profile.MerchantName)
	if provider.StaticQRIS() == "" {
		return fmt.Errorf("QRIS statis outlet tidak ditemukan di profil merchant")
	}

	// 3. Payment service: feed transaksi GoBiz + QRIS dinamis nominal unik.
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

	// 4. Pantau feed sampai Ctrl+C.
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
