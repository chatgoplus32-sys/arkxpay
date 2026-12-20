package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Status transaksi.
const (
	StatusPending = "PENDING"
	StatusPaid    = "PAID"
	StatusExpired = "EXPIRED"
	StatusFailed  = "FAILED"
)

// Mode QR.
const (
	ModeDynamic = "dynamic" // nominal terkunci di QR dinamis
	ModeStatic  = "static"  // QR statis, pembeli memasukkan total persis
)

type User struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	BusinessName string    `json:"business_name"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"password_hash"`
	Balance      int64     `json:"balance"` // saldo kredit (rupiah)
	CreatedAt    time.Time `json:"created_at"`
}

type AuthSession struct {
	TokenHash string    `json:"token_hash"`
	UserID    string    `json:"user_id"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

type QRISRecord struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	Name         string    `json:"name"`
	Payload      string    `json:"payload"` // payload EMVCo statis
	MerchantName string    `json:"merchant_name,omitempty"`
	Mode         string    `json:"mode"`
	IsDefault    bool      `json:"is_default"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type APIKey struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`   // terlihat di dashboard
	KeyHash    string     `json:"key_hash"` // SHA-256; kunci asli hanya tampil sekali
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

type ListenerToken struct {
	UserID     string     `json:"user_id"`
	Prefix     string     `json:"prefix"`
	TokenHash  string     `json:"token_hash"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

type Transaction struct {
	ID           string     `json:"id"`
	UserID       string     `json:"user_id"`
	OrderID      string     `json:"order_id"`
	QRISID       string     `json:"qris_id,omitempty"`
	Mode         string     `json:"mode"`
	Amount       int64      `json:"amount"`       // nominal pokok
	UniqueCode   int64      `json:"unique_code"`  // kode unik
	TotalAmount  int64      `json:"total_amount"` // yang harus dibayar persis
	Status       string     `json:"status"`
	QRString     string     `json:"qr_string"`
	CustomerName string     `json:"customer_name,omitempty"`
	Description  string     `json:"description,omitempty"`
	WebhookURL   string     `json:"webhook_url,omitempty"` // override per transaksi
	FeeHeld      int64      `json:"fee_held"`              // biaya ditahan dari saldo
	FeeSettled   bool       `json:"fee_settled"`           // true setelah PAID (biaya jadi) / refund
	MutationID   string     `json:"mutation_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	PaidAt       *time.Time `json:"paid_at,omitempty"`
}

type Mutation struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	Amount        int64     `json:"amount"`
	Sender        string    `json:"sender,omitempty"`
	Source        string    `json:"source"` // listener | gopay | shopee | manual
	ExternalID    string    `json:"external_id,omitempty"`
	TransactionID string    `json:"transaction_id,omitempty"` // hasil pencocokan
	ReceivedAt    time.Time `json:"received_at"`
}

type WebhookConfig struct {
	UserID    string    `json:"user_id"`
	URL       string    `json:"url"`
	Secret    string    `json:"secret"` // perlu untuk HMAC; file DB 0600
	UpdatedAt time.Time `json:"updated_at"`
}

type WebhookLog struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	TransactionID string    `json:"transaction_id,omitempty"`
	Event         string    `json:"event"`
	URL           string    `json:"url"`
	StatusCode    int       `json:"status_code,omitempty"`
	Attempts      int       `json:"attempts"`
	Success       bool      `json:"success"`
	Error         string    `json:"error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	FinishedAt    time.Time `json:"finished_at"`
}

type BalanceEntry struct {
	ID            string    `json:"id"`
	UserID        string    `json:"user_id"`
	Kind          string    `json:"kind"`   // topup | fee_hold | fee_refund | subscription
	Amount        int64     `json:"amount"` // bertanda: + masuk, - keluar
	BalanceAfter  int64     `json:"balance_after"`
	TransactionID string    `json:"transaction_id,omitempty"`
	Note          string    `json:"note,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type Subscription struct {
	UserID    string    `json:"user_id"`
	Months    int       `json:"months"`
	Price     int64     `json:"price"`
	StartsAt  time.Time `json:"starts_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Detector struct {
	UserID       string     `json:"user_id"`
	Provider     string     `json:"provider"` // gopay | shopee
	Phone        string     `json:"phone,omitempty"`
	MerchantID   string     `json:"merchant_id,omitempty"`
	MerchantName string     `json:"merchant_name,omitempty"`
	StoreID      string     `json:"store_id,omitempty"`
	StaticQRIS   string     `json:"static_qris,omitempty"`
	Status       string     `json:"status"` // connected | error | disconnected
	LastError    string     `json:"last_error,omitempty"`
	LastSyncAt   *time.Time `json:"last_sync_at,omitempty"`
	// Sesi provider terenkripsi AES-256-GCM (JSON gopay.SessionState /
	// shopee.Session). Tidak pernah dikembalikan lewat API.
	SessionEnc string    `json:"session_enc,omitempty"`
	LinkedAt   time.Time `json:"linked_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type database struct {
	Users          []*User          `json:"users"`
	Sessions       []*AuthSession   `json:"sessions"`
	QRIS           []*QRISRecord    `json:"qris"`
	APIKeys        []*APIKey        `json:"api_keys"`
	ListenerTokens []*ListenerToken `json:"listener_tokens"`
	Transactions   []*Transaction   `json:"transactions"`
	Mutations      []*Mutation      `json:"mutations"`
	Webhooks       []*WebhookConfig `json:"webhooks"`
	WebhookLogs    []*WebhookLog    `json:"webhook_logs"`
	BalanceEntries []*BalanceEntry  `json:"balance_entries"`
	Subscriptions  []*Subscription  `json:"subscriptions"`
	Detectors      []*Detector      `json:"detectors"`
}

// store: satu file JSON, ditulis atomik (tmp + rename) dengan permission
// 0600 di direktori 0700. Cukup untuk satu proses; untuk multi-instance
// ganti dengan SQL.
type store struct {
	mu   sync.Mutex
	path string
	db   *database
}

func openStore(dataDir string) (*store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dataDir, "arkxpay-db.json")
	s := &store{path: path, db: &database{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(data, s.db); err != nil {
		return nil, fmt.Errorf("database %s rusak: %w", path, err)
	}
	return s, nil
}

// saveLocked harus dipanggil dengan s.mu terkunci.
func (s *store) saveLocked() error {
	data, err := json.MarshalIndent(s.db, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	return os.Chmod(s.path, 0o600)
}

// --- pencari (panggil dengan mu terkunci) ---

func (db *database) userByEmail(email string) *User {
	for _, u := range db.Users {
		if u.Email == email {
			return u
		}
	}
	return nil
}

func (db *database) userByID(id string) *User {
	for _, u := range db.Users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (db *database) defaultQRIS(userID string) *QRISRecord {
	var first *QRISRecord
	for _, q := range db.QRIS {
		if q.UserID != userID {
			continue
		}
		if q.IsDefault {
			return q
		}
		if first == nil {
			first = q
		}
	}
	return first
}

func (db *database) webhookFor(userID string) *WebhookConfig {
	for _, w := range db.Webhooks {
		if w.UserID == userID {
			return w
		}
	}
	return nil
}

func (db *database) activeSubscription(userID string, now time.Time) *Subscription {
	var best *Subscription
	for _, sub := range db.Subscriptions {
		if sub.UserID == userID && now.Before(sub.ExpiresAt) {
			if best == nil || sub.ExpiresAt.After(best.ExpiresAt) {
				best = sub
			}
		}
	}
	return best
}

func (db *database) detectorFor(userID, provider string) *Detector {
	for _, d := range db.Detectors {
		if d.UserID == userID && d.Provider == provider {
			return d
		}
	}
	return nil
}
