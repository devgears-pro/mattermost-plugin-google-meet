package main

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validKey() string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
}

func validConfiguration() *configuration {
	return &configuration{
		GoogleClientID:     "123456.apps.googleusercontent.com",
		GoogleClientSecret: "test-client-value",
		EncryptionKey:      validKey(),
	}
}

func TestValidateConfiguration(t *testing.T) {
	t.Run("accepts an all-empty unconfigured plugin", func(t *testing.T) {
		c := &configuration{}

		err := validateConfiguration(c)

		require.NoError(t, err)
		assert.Equal(t, configuration{}, *c)
	})

	t.Run("accepts and trims valid settings", func(t *testing.T) {
		key := validKey()
		c := &configuration{
			GoogleClientID:     "  123456.apps.googleusercontent.com\n",
			GoogleClientSecret: "\ttest-client-value ",
			EncryptionKey:      " " + key + " ",
		}

		err := validateConfiguration(c)

		require.NoError(t, err)
		assert.Equal(t, "123456.apps.googleusercontent.com", c.GoogleClientID)
		assert.Equal(t, "test-client-value", c.GoogleClientSecret)
		assert.Equal(t, key, c.EncryptionKey)
	})

	t.Run("accepts an unpadded base64 key", func(t *testing.T) {
		c := validConfiguration()
		c.EncryptionKey = "MTExMTExMTExMTExMTExMTExMTExMTExMTExMTExMTE"

		require.NoError(t, validateConfiguration(c))
	})

	for name, mutate := range map[string]func(*configuration){
		"missing client ID":      func(c *configuration) { c.GoogleClientID = "" },
		"missing client secret":  func(c *configuration) { c.GoogleClientSecret = "" },
		"missing encryption key": func(c *configuration) { c.EncryptionKey = "" },
		"invalid base64 key":     func(c *configuration) { c.EncryptionKey = "not-base64!!!" },
		"short encryption key":   func(c *configuration) { c.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("short")) },
		"long encryption key": func(c *configuration) {
			c.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 33))
		},
		"space inside client ID":   func(c *configuration) { c.GoogleClientID = "client id" },
		"newline inside secret":    func(c *configuration) { c.GoogleClientSecret = "secret\nvalue" },
		"format char in client ID": func(c *configuration) { c.GoogleClientID = "client\uFEFFid" },
		"too long client ID": func(c *configuration) {
			c.GoogleClientID = string(bytes.Repeat([]byte{'a'}, maxCredentialSettingLength+1))
		},
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			c := validConfiguration()
			mutate(c)

			err := validateConfiguration(c)

			require.Error(t, err)
		})
	}

	t.Run("rejects nil configuration", func(t *testing.T) {
		assert.Error(t, validateConfiguration(nil))
	})
}
