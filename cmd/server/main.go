// Command server menjalankan backend HTTP ARKXPAY (dashboard + API).
//
//	ARKXPAY_ADDR=:8080 ARKXPAY_DATA_DIR=./data go run ./cmd/server
//
// Lihat server/README.md untuk konfigurasi dan daftar endpoint.
package main

import (
	"log"

	"github.com/chatgoplus32-sys/arkxpay/server"
)

func main() {
	srv, err := server.New(server.ConfigFromEnv())
	if err != nil {
		log.Fatalf("gagal menyiapkan server: %v", err)
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("server berhenti: %v", err)
	}
}
