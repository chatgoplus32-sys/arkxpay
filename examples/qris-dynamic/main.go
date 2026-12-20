// Command qris-dynamic adalah contoh offline ARKXPAY: mengubah QRIS statis
// menjadi QRIS dinamis bernominal memakai package qris, tanpa jaringan dan
// tanpa login.
//
// Jalankan:
//
//	go run ./examples/qris-dynamic
//	go run ./examples/qris-dynamic -amount 25000
//	ARKXPAY_STATIC_QRIS="000201..." go run ./examples/qris-dynamic -amount 25000
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/chatgoplus32-sys/arkxpay/qris"
)

func main() {
	amount := flag.Int64("amount", 10001, "nominal pembayaran dalam rupiah")
	flag.Parse()

	static := os.Getenv("ARKXPAY_STATIC_QRIS")
	if static == "" {
		// Payload sintetis untuk demo (bukan QRIS merchant sungguhan).
		var err error
		static, err = qris.BuildEmv(qris.EmvTlvMap{
			"00": "01", // payload format
			"01": "11", // point of initiation: statis
			"26": "0012BR.COM.GOPAY00111111111111111111",
			"52": "5912",
			"53": "360", // IDR
			"58": "ID",
			"59": "MERCHANT",
			"60": "Bandung",
			"61": "40123",
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "build QRIS statis contoh:", err)
			os.Exit(1)
		}
		fmt.Println("QRIS statis (contoh sintetis):")
	} else {
		fmt.Println("QRIS statis (dari ARKXPAY_STATIC_QRIS):")
	}
	fmt.Println(static)

	dynamic, err := qris.StaticToDynamicQris(static, *amount)
	if err != nil {
		fmt.Fprintln(os.Stderr, "konversi ke dinamis gagal:", err)
		os.Exit(1)
	}

	fmt.Printf("\nQRIS dinamis Rp%d:\n%s\n", *amount, dynamic)
	fmt.Println("checksum valid:", qris.IsValidQRISChecksum(dynamic))
}
