package server

import (
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"rsc.io/qr"
)

// handleSummary: statistik ringkasan, checklist integrasi, kesehatan komponen.
func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	s.expireDue()
	user := userFrom(r)
	now := s.now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	db := s.store.db
	u := db.userByID(user.ID)

	var volumeToday, volumeTotal, pendingAmount int64
	var paidToday, paidTotal, pendingCount, expiredCount, failedCount int
	for _, tx := range db.Transactions {
		if tx.UserID != u.ID {
			continue
		}
		switch tx.Status {
		case StatusPaid:
			volumeTotal += tx.TotalAmount
			paidTotal++
			if tx.PaidAt != nil && !tx.PaidAt.Before(dayStart) {
				volumeToday += tx.TotalAmount
				paidToday++
			}
		case StatusPending:
			pendingCount++
			pendingAmount += tx.TotalAmount
		case StatusExpired:
			expiredCount++
		case StatusFailed:
			failedCount++
		}
	}
	successRate := 0.0
	if denom := paidTotal + expiredCount + failedCount; denom > 0 {
		successRate = float64(paidTotal) / float64(denom) * 100
	}

	hasQRIS := db.defaultQRIS(u.ID) != nil
	hasDetector := false
	detectorStatus := "disconnected"
	for _, d := range db.Detectors {
		if d.UserID == u.ID && d.Status == "connected" {
			hasDetector = true
			detectorStatus = "connected"
		}
	}
	hasListener := false
	for _, lt := range db.ListenerTokens {
		if lt.UserID == u.ID {
			hasListener = true
		}
	}
	hasAPIKey := false
	for _, k := range db.APIKeys {
		if k.UserID == u.ID && k.RevokedAt == nil {
			hasAPIKey = true
		}
	}
	wh := db.webhookFor(u.ID)
	hasWebhook := wh != nil && wh.URL != ""
	sub := db.activeSubscription(u.ID, now)

	checklist := []map[string]any{
		{"step": "qris", "label": "Hubungkan QRIS statis", "done": hasQRIS},
		{"step": "detector", "label": "Siapkan detektor / listener", "done": hasDetector || hasListener},
		{"step": "api_key", "label": "Buat API key", "done": hasAPIKey},
		{"step": "webhook", "label": "Hubungkan webhook + transaksi uji", "done": hasWebhook && paidTotal+pendingCount > 0},
	}
	done := 0
	for _, c := range checklist {
		if c["done"].(bool) {
			done++
		}
	}

	warnings := []map[string]any{}
	if !hasQRIS {
		warnings = append(warnings, map[string]any{"code": "qris_not_configured", "message": "QRIS belum dikonfigurasi", "action": "/qris"})
	}
	if u.Balance < s.cfg.Fee*10 && sub == nil {
		warnings = append(warnings, map[string]any{"code": "low_balance", "message": "Saldo kredit rendah", "action": "/balance"})
	}
	if !hasDetector && !hasListener {
		warnings = append(warnings, map[string]any{"code": "no_detector", "message": "Detektor pembayaran belum aktif", "action": "/detectors"})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user": publicUser(u),
		"stats": map[string]any{
			"volume_today": volumeToday, "paid_today": paidToday,
			"volume_total": volumeTotal, "paid_total": paidTotal,
			"pending_count": pendingCount, "pending_amount": pendingAmount,
			"expired_count": expiredCount, "success_rate": successRate,
			"balance": u.Balance, "fee_per_transaction": s.cfg.Fee,
		},
		"checklist": map[string]any{"done": done, "total": len(checklist), "steps": checklist},
		"health": map[string]any{
			"account":             "active",
			"qris":                map[bool]string{true: "configured", false: "not_configured"}[hasQRIS],
			"detector":            detectorStatus,
			"listener":            map[bool]string{true: "paired", false: "not_paired"}[hasListener],
			"webhook":             map[bool]string{true: "configured", false: "not_configured"}[hasWebhook],
			"subscription_active": sub != nil,
		},
		"warnings": warnings,
	})
}

// --- checkout pembeli (publik) ---

func (s *Server) findTxPublic(id string) *Transaction {
	s.expireDue()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	for _, tx := range s.store.db.Transactions {
		if tx.ID == id {
			return tx
		}
	}
	return nil
}

func (s *Server) handleCheckout(w http.ResponseWriter, r *http.Request) {
	tx := s.findTxPublic(r.PathValue("id"))
	if tx == nil {
		writeErr(w, errJSON(404, "not_found", "transaksi tidak ditemukan"))
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusOK, map[string]any{"transaction": s.publicTx(r, tx)})
		return
	}
	merchant := ""
	s.store.mu.Lock()
	if q := s.findQRISLocked(tx.UserID, tx.QRISID); q != nil {
		merchant = q.MerchantName
	}
	s.store.mu.Unlock()

	statusText := map[string]string{
		StatusPending: "Menunggu pembayaran", StatusPaid: "LUNAS ✓",
		StatusExpired: "Kedaluwarsa", StatusFailed: "Dibatalkan",
	}[tx.Status]
	remaining := time.Until(tx.ExpiresAt).Round(time.Second)
	if remaining < 0 {
		remaining = 0
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html lang="id"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Pembayaran — ARKXPAY</title>
<style>body{font-family:system-ui,sans-serif;background:#0b1220;color:#e5e7eb;display:flex;justify-content:center;padding:24px}
.card{background:#111827;border:1px solid #1f2937;border-radius:16px;padding:24px;max-width:420px;width:100%%;text-align:center}
.total{font-size:36px;font-weight:800;color:#34d399}.muted{color:#9ca3af;font-size:14px}
img{background:#fff;border-radius:12px;padding:8px;width:260px;height:260px}
.badge{display:inline-block;padding:4px 12px;border-radius:999px;background:#1f2937}</style></head>
<body><div class="card">
<div class="muted">%s</div>
<div class="total">Rp%s</div>
<div class="muted">nominal Rp%s + kode unik Rp%d — bayar persis total ini</div>
<p><img src="/pay/%s/qr.png" alt="QRIS"></p>
<p><span class="badge">%s</span></p>
<p class="muted">Order %s · sisa waktu %s</p>
<p class="muted">Jangan membayar dari akun yang sama dengan akun penerima.</p>
</div>
<script>setTimeout(()=>location.reload(),5000)</script>
</body></html>`,
		html.EscapeString(merchant), formatRupiah(tx.TotalAmount),
		formatRupiah(tx.Amount), tx.UniqueCode, tx.ID,
		html.EscapeString(statusText), html.EscapeString(tx.OrderID), remaining)
}

func (s *Server) handleCheckoutQR(w http.ResponseWriter, r *http.Request) {
	tx := s.findTxPublic(r.PathValue("id"))
	if tx == nil {
		writeErr(w, errJSON(404, "not_found", "transaksi tidak ditemukan"))
		return
	}
	code, err := qr.Encode(tx.QRString, qr.M)
	if err != nil {
		writeErr(w, errJSON(500, "qr_encode_failed", "gagal membuat gambar QR"))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(code.PNG())
}

func formatRupiah(n int64) string {
	s := fmt.Sprintf("%d", n)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, c)
	}
	return string(out)
}
