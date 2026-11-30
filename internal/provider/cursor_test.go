package provider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mariandotg/riserva/internal/quota"
)

func TestCursorSuccess(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	tok := fakeJWT(map[string]any{"sub": "auth0|user_test", "exp": now.Add(time.Hour).Unix()})
	var cookie string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie = r.Header.Get("Cookie")
		_, _ = w.Write([]byte(`{
			"billingCycleEnd": "2026-12-15T00:00:00.000Z",
			"individualUsage": {"plan": {"totalPercentUsed": 40.5, "autoPercentUsed": 10, "apiPercentUsed": "bad"}}
		}`))
	}))
	t.Cleanup(srv.Close)
	got := (&Cursor{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		Now:      func() time.Time { return now },
		Token:    func(context.Context) (string, error) { return tok, nil },
	}).Fetch(t.Context())
	if got.Status != quota.StatusOK {
		t.Fatalf("%s %s", got.Status, got.Reason)
	}
	wantCookie := "WorkosCursorSessionToken=user_test%3A%3A" + tok
	if cookie != wantCookie {
		t.Fatal("cookie was not built from the user id and token")
	}
	if len(got.Windows) != 1 || got.Windows[0].Name != "plan" || got.Windows[0].UsedPercent != 40.5 {
		t.Fatalf("%+v", got.Windows)
	}
	if got.Windows[0].ResetsAt != "2026-12-15T00:00:00Z" {
		t.Fatalf("reset %s", got.Windows[0].ResetsAt)
	}
	if strings.Contains(mustJSON(t, got), tok) {
		t.Fatal("report contains the token")
	}
}

func TestCursorMissingCreds(t *testing.T) {
	got := (&Cursor{Token: func(context.Context) (string, error) {
		return "", errNoCreds
	}}).Fetch(t.Context())
	if got.Reason != "no credentials" {
		t.Fatalf("%s", got.Reason)
	}
}

func TestCursorUnauthorized(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	tok := fakeJWT(map[string]any{"sub": "user_test", "exp": now.Add(time.Hour).Unix()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"secret-cursor-body"}`))
	}))
	t.Cleanup(srv.Close)
	got := (&Cursor{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		Now:      func() time.Time { return now },
		Token:    func(context.Context) (string, error) { return tok, nil },
	}).Fetch(t.Context())
	if got.Reason != "http 401" || strings.Contains(got.Reason, "secret-cursor-body") {
		t.Fatalf("%s", got.Reason)
	}
}

func TestCursorMalformed(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	tok := fakeJWT(map[string]any{"sub": "user_test", "exp": now.Add(time.Hour).Unix()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"individualUsage":`))
	}))
	t.Cleanup(srv.Close)
	got := (&Cursor{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		Now:      func() time.Time { return now },
		Token:    func(context.Context) (string, error) { return tok, nil },
	}).Fetch(t.Context())
	if got.Reason != "unexpected response" {
		t.Fatalf("%s", got.Reason)
	}
}

func TestCursorEnterpriseOverall(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	tok := fakeJWT(map[string]any{"sub": "user_test", "exp": now.Add(time.Hour).Unix()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"individualUsage":{"overall":{"used":7384,"limit":10000}}}`))
	}))
	t.Cleanup(srv.Close)
	got := (&Cursor{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		Now:      func() time.Time { return now },
		Token:    func(context.Context) (string, error) { return tok, nil },
	}).Fetch(t.Context())
	if got.Status != quota.StatusOK || got.Windows[0].UsedPercent != 73.84 {
		t.Fatalf("%s %+v", got.Reason, got.Windows)
	}
}

func TestCursorUnlimited(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	tok := fakeJWT(map[string]any{"sub": "user_test", "exp": now.Add(time.Hour).Unix()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"isUnlimited":true}`))
	}))
	t.Cleanup(srv.Close)
	got := (&Cursor{
		Client:   srv.Client(),
		Endpoint: srv.URL,
		Now:      func() time.Time { return now },
		Token:    func(context.Context) (string, error) { return tok, nil },
	}).Fetch(t.Context())
	if got.Reason != "unlimited plan" {
		t.Fatalf("%s", got.Reason)
	}
}

func TestDecryptChromium(t *testing.T) {
	key, err := pbkdf2.Key(sha1.New, "secret", []byte("saltysalt"), 1003, 16)
	if err != nil {
		t.Fatal(err)
	}
	const wantKey = "1a7404704ee35b4506624ed49171a534"
	if hexEncode(key) != wantKey {
		t.Fatalf("key %x", key)
	}
	plain := []byte("eyJhbGciOiJub25lIn0.payload.sig")
	stored := "cursor-safe-storage:v1:" + base64.StdEncoding.EncodeToString(encryptV10(plain, key))
	got, err := decodeStoredToken(stored, func(account string) (string, error) {
		if account != "Cursor Key" {
			return "", errNoCreds
		}
		return "secret", nil
	})
	if err != nil || got != string(plain) {
		t.Fatalf("got %q err %v", got, err)
	}
}

func encryptV10(plain, key []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	padded := pkcs7Pad(plain)
	out := make([]byte, len(padded))
	iv := bytesRepeatSpace(aes.BlockSize)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return append([]byte("v10"), out...)
}

func pkcs7Pad(b []byte) []byte {
	n := aes.BlockSize - len(b)%aes.BlockSize
	out := append([]byte{}, b...)
	for i := 0; i < n; i++ {
		out = append(out, byte(n))
	}
	return out
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2] = digits[c>>4]
		out[i*2+1] = digits[c&0x0f]
	}
	return string(out)
}
