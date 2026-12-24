package secrets

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testKey() []byte {
	return bytes.Repeat([]byte{0x2a}, KeySize)
}

func TestParseKey(t *testing.T) {
	key := testKey()
	padded := base64.StdEncoding.EncodeToString(key)
	unpadded := strings.TrimRight(padded, "=")

	for name, raw := range map[string]string{
		"padded":   padded,
		"unpadded": unpadded,
		"spaces":   "  " + padded + "\n",
	} {
		t.Run("accepts "+name, func(t *testing.T) {
			got, err := ParseKey(raw)

			require.NoError(t, err)
			assert.Equal(t, key, got)
		})
	}

	for name, raw := range map[string]string{
		"empty":          "",
		"invalid base64": "not-base64!!!",
		"short key":      base64.StdEncoding.EncodeToString([]byte("too short")),
		"long key":       base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, KeySize+1)),
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := ParseKey(raw)

			assert.ErrorIs(t, err, ErrInvalidKey)
		})
	}
}

func TestEncryptDecrypt(t *testing.T) {
	key := testKey()
	plaintext := []byte(`{"access_token":"secret-access","refresh_token":"secret-refresh"}`)

	first, err := Encrypt(key, plaintext)
	require.NoError(t, err)
	second, err := Encrypt(key, plaintext)
	require.NoError(t, err)

	assert.NotEqual(t, first, second, "a fresh nonce must be used for every encryption")
	assert.NotContains(t, string(first), "secret-access")
	assert.NotContains(t, string(first), "secret-refresh")

	decrypted, err := Decrypt(key, first)
	require.NoError(t, err)
	assert.Equal(t, plaintext, decrypted)
}

func TestDecryptRejectsTamperedOrWrongKey(t *testing.T) {
	key := testKey()
	plaintext := []byte("shared google token")
	encrypted, err := Encrypt(key, plaintext)
	require.NoError(t, err)

	wrongKey := bytes.Repeat([]byte{0x7f}, KeySize)
	_, err = Decrypt(wrongKey, encrypted)
	assert.ErrorIs(t, err, ErrInvalidCiphertext)

	tampered := bytes.Clone(encrypted)
	tampered[len(tampered)-1] ^= 0x01
	_, err = Decrypt(key, tampered)
	assert.ErrorIs(t, err, ErrInvalidCiphertext)

	_, err = Decrypt(key, encrypted[:4])
	assert.ErrorIs(t, err, ErrInvalidCiphertext)

	_, err = Decrypt(key[:KeySize-1], encrypted)
	assert.ErrorIs(t, err, ErrInvalidKey)

	_, err = Encrypt([]byte("short"), plaintext)
	assert.ErrorIs(t, err, ErrInvalidKey)
}
