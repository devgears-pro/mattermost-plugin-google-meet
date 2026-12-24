package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateConfiguration(t *testing.T) {
	for name, tc := range map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"accepts a Meet room URL": {
			input: "https://meet.google.com/abc-defg-hij",
			want:  "https://meet.google.com/abc-defg-hij",
		},
		"accepts digits in the meeting code": {
			input: "https://meet.google.com/abc-1234-xyz",
			want:  "https://meet.google.com/abc-1234-xyz",
		},
		"normalizes the host": {
			input: "https://MEET.GOOGLE.COM/abc-defg-hij",
			want:  "https://meet.google.com/abc-defg-hij",
		},
		"rejects surrounding whitespace": {
			input:   "  https://meet.google.com/abc-defg-hij  ",
			wantErr: true,
		},
		"rejects query parameters": {
			input:   "https://meet.google.com/abc-defg-hij?authuser=0",
			wantErr: true,
		},
		"rejects a U+FEFF payload": {
			input:   "https://meet.google.com/abc-defg-hij?x=\uFEFF[click](https://evil.example)",
			wantErr: true,
		},
		"rejects a missing URL": {
			input:   "",
			wantErr: true,
		},
		"rejects whitespace only": {
			input:   "   ",
			wantErr: true,
		},
		"rejects http": {
			input:   "http://meet.google.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects another host": {
			input:   "https://example.com/abc-defg-hij",
			wantErr: true,
		},
		"rejects a lookalike host": {
			input:   "https://meet.google.com.evil.example/abc-defg-hij",
			wantErr: true,
		},
		"rejects a missing room path": {
			input:   "https://meet.google.com/",
			wantErr: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := &configuration{MeetURL: tc.input}

			err := validateConfiguration(c)

			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "MeetURL")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, c.MeetURL)
		})
	}

	t.Run("rejects a nil configuration", func(t *testing.T) {
		assert.Error(t, validateConfiguration(nil))
	})
}
