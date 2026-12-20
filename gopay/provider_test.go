package gopay

import (
	"context"
	"testing"
	"time"
)

// Synthetic static QRIS (same fixture as examples/qris-dynamic).
const testStaticQRIS = "00020101021126360012BR.COM.GOPAY001111111111111111115204591253033605802ID5908MERCHANT6007Bandung61054012363045D6F"

func TestNewProviderWithoutSessionIsUnauthenticated(t *testing.T) {
	p := NewProvider(ProviderConfig{})
	if p.Authenticated() {
		t.Fatal("expected unauthenticated without a session")
	}
	if _, err := p.Payments(); err == nil {
		t.Fatal("expected Payments to fail before login/profile resolution")
	}
	if _, err := p.GetMerchantProfile(context.Background()); err == nil {
		t.Fatal("expected GetMerchantProfile to fail before login")
	}
}

func TestNewProviderRestoresSession(t *testing.T) {
	p := NewProvider(ProviderConfig{
		Session: &SessionState{
			Tokens:   TokenSet{AccessToken: "access", RefreshToken: "refresh"},
			DeviceID: "device-1",
		},
	})
	if !p.Authenticated() {
		t.Fatal("expected authenticated with restored tokens")
	}
	got := p.ExportSession()
	if got.Tokens.AccessToken != "access" || got.DeviceID != "device-1" {
		t.Fatalf("unexpected exported session: %+v", got)
	}
}

func TestAuthenticatedRejectsExpiredTokens(t *testing.T) {
	p := NewProvider(ProviderConfig{
		Session: &SessionState{Tokens: TokenSet{
			AccessToken: "access",
			ExpiresAt:   time.Now().Add(-time.Minute).UnixMilli(),
		}},
	})
	if p.Authenticated() {
		t.Fatal("expected expired tokens to report unauthenticated")
	}
}

func TestPaymentsBuildsServiceOnceProfileResolved(t *testing.T) {
	p := NewProvider(ProviderConfig{
		Session:    &SessionState{Tokens: TokenSet{AccessToken: "access"}},
		StaticQRIS: testStaticQRIS,
	})
	// Simulate GetMerchantProfile having resolved the merchant, without
	// touching the live API.
	p.mu.Lock()
	p.merchantID = "merchant-1"
	p.mu.Unlock()

	svc, err := p.Payments()
	if err != nil {
		t.Fatalf("Payments: %v", err)
	}
	again, err := p.Payments()
	if err != nil {
		t.Fatalf("Payments (again): %v", err)
	}
	if svc != again {
		t.Fatal("expected the same cached payment service")
	}
	if p.StaticQRIS() != testStaticQRIS {
		t.Fatal("expected configured static QRIS to be bound")
	}
}

func TestPaymentsRequiresStaticQRIS(t *testing.T) {
	p := NewProvider(ProviderConfig{
		Session: &SessionState{Tokens: TokenSet{AccessToken: "access"}},
	})
	p.mu.Lock()
	p.merchantID = "merchant-1"
	p.mu.Unlock()
	if _, err := p.Payments(); err == nil {
		t.Fatal("expected Payments to fail without a static QRIS")
	}
}

func TestSetStaticQRISValidatesChecksum(t *testing.T) {
	p := NewProvider(ProviderConfig{})
	if err := p.SetStaticQRIS("not-a-qris"); err == nil {
		t.Fatal("expected invalid QRIS checksum to be rejected")
	}
	if err := p.SetStaticQRIS(testStaticQRIS); err != nil {
		t.Fatalf("SetStaticQRIS(valid): %v", err)
	}
}
