package agents

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	zcodeCredentialsFile = "credentials.json"
	zcodeSecretFile      = "credential-secret"
	zcodeCipherPrefix    = "enc:v2:env:"
)

var (
	errZCodeKeyUnavailable  = &zcodeAuthError{"credential_store_unavailable"}
	errZCodeValueUnreadable = &zcodeAuthError{"credential_value_unreadable"}
	errZCodeCipherOperation = errors.New("unsupported credential cipher operation")
)

type zcodeAuthError struct{ code string }

func (e *zcodeAuthError) Error() string { return zcodeAuthReasons[e.code] + " (" + e.code + ")" }

// The CLI and the app-server host use the same private credential file and
// ZCode's managed-secret cipher. Session storage has its own directory.
type zcodeCredentialStore struct{ path string }

func newZCodeCredentialStore(dir string) *zcodeCredentialStore {
	return &zcodeCredentialStore{path: filepath.Join(dir, zcodeCredentialsFile)}
}
func (s *zcodeCredentialStore) secretPath() string {
	return filepath.Join(filepath.Dir(s.path), zcodeSecretFile)
}
func (s *zcodeCredentialStore) key() ([]byte, error) {
	secret, err := os.ReadFile(s.secretPath())
	if err != nil || len(secret) < 32 || len(secret) > 4096 {
		return nil, errZCodeKeyUnavailable
	}
	key := sha256.Sum256(secret)
	return key[:], nil
}
func (s *zcodeCredentialStore) secret(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	var entries map[string]string
	if err != nil || json.Unmarshal(raw, &entries) != nil {
		return "", errZCodeValueUnreadable
	}
	value := entries[name]
	if value == "" {
		return "", nil
	}
	return s.cipher(ctx, "decrypt", value)
}
func (s *zcodeCredentialStore) cipher(ctx context.Context, operation, value string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key, err := s.key()
	if err != nil {
		return "", err
	}
	switch operation {
	case "decrypt":
		return zcodeUnseal(value, key)
	case "encrypt":
		return zcodeSeal(value, key)
	}
	return "", errZCodeCipherOperation
}
func zcodeKeyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])[:24]
}
func zcodeUnseal(value string, key []byte) (string, error) {
	payload, ok := strings.CutPrefix(value, zcodeCipherPrefix+zcodeKeyFingerprint(key)+":")
	if !ok {
		return "", errZCodeValueUnreadable
	}
	parts := strings.Split(payload, ".")
	if len(parts) != 3 {
		return "", errZCodeValueUnreadable
	}
	var decoded [3][]byte
	for i, part := range parts {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			return "", errZCodeValueUnreadable
		}
		decoded[i] = raw
	}
	gcm, err := zcodeGCM(key)
	if err != nil || len(decoded[0]) != gcm.NonceSize() || len(decoded[1]) != gcm.Overhead() {
		return "", errZCodeValueUnreadable
	}
	plain, err := gcm.Open(nil, decoded[0], append(decoded[2], decoded[1]...), nil)
	if err != nil {
		return "", errZCodeValueUnreadable
	}
	return string(plain), nil
}
func zcodeSeal(value string, key []byte) (string, error) {
	gcm, err := zcodeGCM(key)
	if err != nil {
		return "", errZCodeValueUnreadable
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err = rand.Read(iv); err != nil {
		return "", err
	}
	body := gcm.Seal(nil, iv, []byte(value), nil)
	n := len(body) - gcm.Overhead()
	enc := base64.RawURLEncoding.EncodeToString
	return zcodeCipherPrefix + zcodeKeyFingerprint(key) + ":" + strings.Join([]string{enc(iv), enc(body[n:]), enc(body[:n])}, "."), nil
}
func zcodeGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
