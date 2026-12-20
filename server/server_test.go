package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testQRIS = "00020101021126360012BR.COM.GOPAY001111111111111111115204591253033605802ID5908MERCHANT6007Bandung61054012363045D6F"

type testEnv struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	token  string
	apiKey string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	srv, err := New(Config{
		DataDir: t.TempDir(), DevMode: true,
		WebhookAttempts: 3, WebhookBackoff: time.Millisecond,
		DetectorPollInterval: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	t.Cleanup(srv.Close)
	return &testEnv{t: t, srv: srv, ts: ts}
}

func (e *testEnv) do(method, path, token string, body any, headers map[string]string) (int, map[string]any) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func (e *testEnv) registerAndSetup() {
	e.t.Helper()
	status, resp := e.do("POST", "/api/auth/register", "", map[string]any{
		"name": "Citra", "business_name": "Toko Uji",
		"email": "citra@example.com", "password": "password-kuat",
	}, nil)
	if status != http.StatusCreated {
		e.t.Fatalf("register: %d %v", status, resp)
	}
	e.token = resp["token"].(string)

	status, resp = e.do("POST", "/api/qris", e.token, map[string]any{
		"name": "QRIS Utama", "payload": testQRIS, "mode": "dynamic",
	}, nil)
	if status != http.StatusCreated {
		e.t.Fatalf("create qris: %d %v", status, resp)
	}

	// Top up manual (DevMode).
	status, resp = e.do("POST", "/api/balance/topup", e.token, map[string]any{"amount": 50000}, nil)
	if status != http.StatusOK {
		e.t.Fatalf("topup: %d %v", status, resp)
	}

	status, resp = e.do("POST", "/api/api-keys", e.token, map[string]any{"name": "integrasi"}, nil)
	if status != http.StatusCreated {
		e.t.Fatalf("api key: %d %v", status, resp)
	}
	e.apiKey = resp["key"].(string)
}

func TestFullFlowPaidAndWebhook(t *testing.T) {
	env := newTestEnv(t)
	env.registerAndSetup()

	// Server webhook penerima.
	var mu sync.Mutex
	var received []map[string]any
	var signatures []string
	var rawBodies [][]byte
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		mu.Lock()
		received = append(received, payload)
		signatures = append(signatures, r.Header.Get("X-ARKXPAY-Signature"))
		rawBodies = append(rawBodies, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()

	status, resp := env.do("PUT", "/api/webhook", env.token, map[string]any{"url": hook.URL}, nil)
	if status != http.StatusOK {
		t.Fatalf("put webhook: %d %v", status, resp)
	}
	_, resp = env.do("POST", "/api/webhook/reveal-secret", env.token, nil, nil)
	secret := resp["secret"].(string)

	// Buat transaksi via API key.
	status, resp = env.do("POST", "/api/v1/transactions", "", map[string]any{
		"amount": 10000, "order_id": "order-1", "expired_minutes": 30,
	}, map[string]string{"X-API-Key": env.apiKey})
	if status != http.StatusCreated {
		t.Fatalf("create tx: %d %v", status, resp)
	}
	tx := resp["transaction"].(map[string]any)
	total := int64(tx["total_amount"].(float64))
	if total != 10001 {
		t.Fatalf("total = %d, want 10001 (10000 + kode unik 1)", total)
	}
	if tx["status"] != StatusPending || tx["qr_string"] == testQRIS {
		t.Fatalf("tx tidak pending/dinamis: %v", tx)
	}
	if !strings.Contains(tx["checkout_url"].(string), "/pay/") {
		t.Fatalf("checkout_url aneh: %v", tx["checkout_url"])
	}

	// Saldo terpotong biaya ditahan Rp100.
	_, resp = env.do("GET", "/api/balance", env.token, nil, nil)
	if resp["balance"].(float64) != 49900 {
		t.Fatalf("balance = %v, want 49900", resp["balance"])
	}

	// Token listener + mutasi masuk senilai total -> PAID.
	_, resp = env.do("POST", "/api/listener/token/rotate", env.token, nil, nil)
	deviceToken := resp["token"].(string)
	status, resp = env.do("POST", "/api/v1/mutations", "", map[string]any{
		"amount": total, "sender": "Pembeli", "source": "listener", "external_id": "mut-1",
	}, map[string]string{"X-Device-Token": deviceToken})
	if status != http.StatusCreated || resp["matched"] != true {
		t.Fatalf("mutation: %d %v", status, resp)
	}

	// Status via by-order.
	status, resp = env.do("GET", "/api/v1/transactions/by-order/order-1", "", nil,
		map[string]string{"X-API-Key": env.apiKey})
	if status != http.StatusOK || resp["transaction"].(map[string]any)["status"] != StatusPaid {
		t.Fatalf("status tx: %d %v", status, resp)
	}

	// Webhook terkirim + tanda tangan valid.
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(received)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) == 0 {
		t.Fatal("webhook tidak terkirim")
	}
	if received[0]["event"] != "transaction.paid" {
		t.Fatalf("event webhook = %v", received[0]["event"])
	}
	if !VerifyWebhookSignature(secret, signatures[0], rawBodies[0], time.Now()) {
		t.Fatal("tanda tangan webhook tidak valid")
	}

	// Ringkasan dashboard.
	_, resp = env.do("GET", "/api/dashboard/summary", env.token, nil, nil)
	stats := resp["stats"].(map[string]any)
	if stats["paid_total"].(float64) != 1 || stats["volume_total"].(float64) != float64(total) {
		t.Fatalf("stats aneh: %v", stats)
	}
}

func TestExpiryRefundsFee(t *testing.T) {
	env := newTestEnv(t)
	env.registerAndSetup()

	// Majukan jam server melewati kedaluwarsa.
	base := time.Now()
	env.srv.cfg.Now = func() time.Time { return base }
	status, resp := env.do("POST", "/api/v1/transactions", "", map[string]any{
		"amount": 20000, "order_id": "order-exp", "expired_minutes": 5,
	}, map[string]string{"X-API-Key": env.apiKey})
	if status != http.StatusCreated {
		t.Fatalf("create tx: %d %v", status, resp)
	}
	txID := resp["transaction"].(map[string]any)["id"].(string)

	env.srv.cfg.Now = func() time.Time { return base.Add(6 * time.Minute) }
	status, resp = env.do("GET", "/api/v1/transactions/"+txID, "", nil,
		map[string]string{"X-API-Key": env.apiKey})
	if status != http.StatusOK || resp["transaction"].(map[string]any)["status"] != StatusExpired {
		t.Fatalf("tx harus EXPIRED: %d %v", status, resp)
	}
	_, resp = env.do("GET", "/api/balance", env.token, nil, nil)
	if resp["balance"].(float64) != 50000 {
		t.Fatalf("biaya harus kembali; balance = %v", resp["balance"])
	}
}

func TestAuthAndValidationFailures(t *testing.T) {
	env := newTestEnv(t)

	// Tanpa sesi.
	if status, _ := env.do("GET", "/api/dashboard/summary", "", nil, nil); status != 401 {
		t.Fatalf("tanpa sesi harus 401, dapat %d", status)
	}
	// API key salah.
	if status, _ := env.do("POST", "/api/v1/transactions", "", map[string]any{"amount": 10000},
		map[string]string{"X-API-Key": "ark_live_salah"}); status != 401 {
		t.Fatalf("api key salah harus 401, dapat %d", status)
	}
	// Password lemah.
	if status, _ := env.do("POST", "/api/auth/register", "", map[string]any{
		"name": "X", "email": "x@example.com", "password": "123",
	}, nil); status != 422 {
		t.Fatalf("password lemah harus 422, dapat %d", status)
	}

	env.registerAndSetup()
	// Login password salah.
	if status, _ := env.do("POST", "/api/auth/login", "", map[string]any{
		"email": "citra@example.com", "password": "salah-password",
	}, nil); status != 401 {
		t.Fatalf("login salah harus 401, dapat %d", status)
	}
	// QRIS checksum rusak.
	if status, _ := env.do("POST", "/api/qris", env.token, map[string]any{
		"payload": testQRIS[:len(testQRIS)-4] + "0000",
	}, nil); status != 422 {
		t.Fatalf("QRIS rusak harus 422, dapat %d", status)
	}
	// Amount di luar batas.
	if status, _ := env.do("POST", "/api/v1/transactions", "", map[string]any{
		"amount": 500, "order_id": "kecil",
	}, map[string]string{"X-API-Key": env.apiKey}); status != 422 {
		t.Fatalf("amount kecil harus 422, dapat %d", status)
	}
	// Order duplikat.
	body := map[string]any{"amount": 10000, "order_id": "dup"}
	if status, _ := env.do("POST", "/api/v1/transactions", "", body,
		map[string]string{"X-API-Key": env.apiKey}); status != 201 {
		t.Fatalf("tx pertama harus 201, dapat %d", status)
	}
	if status, _ := env.do("POST", "/api/v1/transactions", "", body,
		map[string]string{"X-API-Key": env.apiKey}); status != 409 {
		t.Fatalf("order duplikat harus 409, dapat %d", status)
	}
	// Mutasi tanpa token perangkat.
	if status, _ := env.do("POST", "/api/v1/mutations", "", map[string]any{"amount": 10001}, nil); status != 401 {
		t.Fatalf("mutasi tanpa token harus 401, dapat %d", status)
	}
}

func TestSubscriptionMakesFeeZero(t *testing.T) {
	env := newTestEnv(t)
	env.registerAndSetup()

	status, resp := env.do("POST", "/api/subscription", env.token, map[string]any{"months": 1}, nil)
	if status != http.StatusCreated {
		t.Fatalf("beli langganan: %d %v", status, resp)
	}
	// Saldo 50000 - 10000 = 40000; transaksi berikutnya tanpa biaya.
	status, resp = env.do("POST", "/api/v1/transactions", "", map[string]any{
		"amount": 15000, "order_id": "order-sub",
	}, map[string]string{"X-API-Key": env.apiKey})
	if status != http.StatusCreated {
		t.Fatalf("create tx: %d %v", status, resp)
	}
	if resp["transaction"].(map[string]any)["fee_held"].(float64) != 0 {
		t.Fatalf("fee harus 0 saat langganan aktif: %v", resp)
	}
	_, resp = env.do("GET", "/api/balance", env.token, nil, nil)
	if resp["balance"].(float64) != 40000 {
		t.Fatalf("balance = %v, want 40000", resp["balance"])
	}
}

func TestWebhookSSRFRejectedOutsideDev(t *testing.T) {
	srv, err := New(Config{DataDir: t.TempDir(), DetectorPollInterval: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for _, raw := range []string{
		"http://127.0.0.1:8080/hook", "http://localhost/hook",
		"http://192.168.1.10/hook", "ftp://example.com/hook",
	} {
		if err := srv.validateWebhookURL(raw); err == nil {
			t.Fatalf("URL %s harus ditolak", raw)
		}
	}
}

func TestPasswordHashing(t *testing.T) {
	h := hashPassword("rahasia-123")
	if strings.Contains(h, "rahasia") {
		t.Fatal("hash mengandung plaintext")
	}
	if !verifyPassword("rahasia-123", h) || verifyPassword("salah", h) {
		t.Fatal("verifikasi password gagal")
	}
}
