package auth_test

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/EvgeniyAleksandrov/gophermart/internal/auth"
	"golang.org/x/crypto/argon2"

	"github.com/stretchr/testify/require"
)

func TestPasswordHasher(t *testing.T) {
	hasher := auth.NewPasswordHasher()

	tests := map[string]struct {
		password  string
		candidate string
		matches   bool
	}{
		"long password": {
			password:  strings.Repeat("я", 1000),
			candidate: strings.Repeat("я", 1000),
			matches:   true,
		},
		"long suffix differs": {
			password:  strings.Repeat("a", 1000) + "x",
			candidate: strings.Repeat("a", 1000) + "y",
		},
		"only spaces": {
			password:  " ",
			candidate: " ",
			matches:   true,
		},
		"same": {
			password:  "password",
			candidate: "password",
			matches:   true,
		},
		"wrong": {
			password:  "password",
			candidate: "other",
		},
		"case": {
			password:  "password",
			candidate: "Password",
		},
		"spaces": {
			password:  "password",
			candidate: " password ",
		},
		"unicode": {
			password:  "пароль",
			candidate: "пароль",
			matches:   true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.matches, hasher.Matches(tc.candidate, hasher.Hash(tc.password)))
		})
	}

	require.False(t, hasher.Matches("password", "invalid hash"))
}

func TestPasswordHasherFormat(t *testing.T) {
	hasher := auth.NewPasswordHasher()
	hash := hasher.Hash("password")
	second := hasher.Hash("password")
	require.NotEqual(t, hash, second)
	parts := strings.Split(hash, "$")
	require.Len(t, parts, 6)
	require.Equal(t, []string{"", "argon2id", "v=19", "m=19456,t=2,p=1"}, parts[:4])
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	require.NoError(t, err)
	require.Len(t, salt, 16)
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	require.NoError(t, err)
	require.Equal(t, argon2.IDKey([]byte("password"), salt, 2, 19456, 1, 32), key)
	require.NotEqual(t, parts[4], strings.Split(second, "$")[4])
	require.True(t, auth.NewPasswordHasher().Matches("password", hash))
	require.True(t, hasher.Matches("password", second))
}

func TestPasswordHasherMatchesHashWithPreviousParameters(t *testing.T) {
	const (
		password = "password"
		memory   = 8 * 1024
		time     = 1
		threads  = 2
	)

	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte(password), salt, time, memory, threads, 32)
	hash := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memory, time, threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))

	hasher := auth.NewPasswordHasher()
	require.True(t, hasher.Matches(password, hash))
	require.False(t, hasher.Matches("other", hash))
}

func TestPasswordHasherRejectsInvalidHashes(t *testing.T) {
	hasher := auth.NewPasswordHasher()
	hash := hasher.Hash("password")
	parts := strings.Split(hash, "$")
	tests := map[string]struct {
		hash string
	}{
		"empty": {
			hash: "",
		},
		"legacy MD5": {
			hash: "5f4dcc3b5aa765d61d8327deb882cf99",
		},
		"algorithm": {
			hash: strings.Replace(hash, "argon2id", "argon2xx", 1),
		},
		"version": {
			hash: strings.Replace(hash, "v=19", "v=18", 1),
		},
		"memory": {
			hash: strings.Replace(hash, "19456", "99999", 1),
		},
		"missing parameter": {
			hash: strings.Replace(hash, "m=19456,t=2,p=1", "t=2,p=1", 1),
		},
		"missing parameter prefix": {
			hash: strings.Replace(hash, "m=19456", "19456", 1),
		},
		"non-numeric memory": {
			hash: strings.Replace(hash, "m=19456", "m=abc", 1),
		},
		"non-numeric iterations": {
			hash: strings.Replace(hash, "t=2", "t=abc", 1),
		},
		"non-numeric parallelism": {
			hash: strings.Replace(hash, "p=1", "p=abc", 1),
		},
		"zero memory": {
			hash: strings.Replace(hash, "m=19456", "m=0", 1),
		},
		"zero iterations": {
			hash: strings.Replace(hash, "t=2", "t=0", 1),
		},
		"zero parallelism": {
			hash: strings.Replace(hash, "p=1", "p=0", 1),
		},
		"memory overflow": {
			hash: strings.Replace(hash, "m=19456", "m=4294967296", 1),
		},
		"iterations overflow": {
			hash: strings.Replace(hash, "t=2", "t=4294967296", 1),
		},
		"parallelism overflow": {
			hash: strings.Replace(hash, "p=1", "p=256", 1),
		},
		"extra parameter": {
			hash: strings.Replace(hash, "m=19456,t=2,p=1", "m=19456,t=2,p=1,x=1", 1),
		},
		"invalid salt": {
			hash: strings.Replace(hash, parts[4], strings.Repeat("!", 22), 1),
		},
		"invalid key": {
			hash: strings.Replace(hash, parts[5], strings.Repeat("!", 43), 1),
		},
		"short salt": {
			hash: strings.Replace(hash, parts[4], parts[4][:21], 1),
		},
		"short key": {
			hash: hash[:len(hash)-1],
		},
		"extra field": {
			hash: hash + "$extra",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			require.False(t, hasher.Matches("password", tc.hash))
		})
	}
}
