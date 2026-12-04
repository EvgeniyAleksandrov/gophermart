// Package auth provides password hashing and JWT authentication.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	passwordMemory     = 19 * 1024
	passwordTime       = 2
	passwordThreads    = 1
	passwordSaltLength = 16
	passwordKeyLength  = 32
	passwordHashLength = 97
)

type PasswordHasher struct {
}

func NewPasswordHasher() *PasswordHasher {
	return &PasswordHasher{}
}

func (h *PasswordHasher) Hash(password string) string {
	salt := make([]byte, passwordSaltLength)

	rand.Read(salt)

	key := argon2.IDKey([]byte(password), salt, passwordTime, passwordMemory, passwordThreads, passwordKeyLength)

	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, passwordMemory, passwordTime, passwordThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func (h *PasswordHasher) Matches(password, hash string) bool {
	if len(hash) != passwordHashLength {
		return false
	}

	parts := strings.Split(hash, "$")

	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" ||
		parts[2] != fmt.Sprintf("v=%d", argon2.Version) ||
		parts[3] != fmt.Sprintf("m=%d,t=%d,p=%d", passwordMemory, passwordTime, passwordThreads) {
		return false
	}

	salt, err := base64.RawStdEncoding.Strict().DecodeString(parts[4])
	if err != nil || len(salt) != passwordSaltLength {
		return false
	}

	key, err := base64.RawStdEncoding.Strict().DecodeString(parts[5])
	if err != nil || len(key) != passwordKeyLength {
		return false
	}

	candidate := argon2.IDKey([]byte(password), salt, passwordTime, passwordMemory, passwordThreads, passwordKeyLength)

	return subtle.ConstantTimeCompare(candidate, key) == 1
}
