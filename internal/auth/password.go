// Package auth provides password hashing and JWT authentication.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	passwordMemory     = 19 * 1024
	passwordTime       = 2
	passwordThreads    = 1
	passwordSaltLength = 16
	passwordKeyLength  = 32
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
	parts := strings.Split(hash, "$")

	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" ||
		parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false
	}

	memory, time, threads, ok := parsePasswordParameters(parts[3])
	if !ok {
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

	candidate := argon2.IDKey([]byte(password), salt, time, memory, threads, passwordKeyLength)

	return subtle.ConstantTimeCompare(candidate, key) == 1
}

func parsePasswordParameters(parameters string) (uint32, uint32, uint8, bool) {
	parts := strings.Split(parameters, ",")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}

	memoryPart, ok := strings.CutPrefix(parts[0], "m=")
	if !ok {
		return 0, 0, 0, false
	}
	timePart, ok := strings.CutPrefix(parts[1], "t=")
	if !ok {
		return 0, 0, 0, false
	}
	threadsPart, ok := strings.CutPrefix(parts[2], "p=")
	if !ok {
		return 0, 0, 0, false
	}

	memory, err := strconv.ParseUint(memoryPart, 10, 32)
	if err != nil || memory == 0 {
		return 0, 0, 0, false
	}
	time, err := strconv.ParseUint(timePart, 10, 32)
	if err != nil || time == 0 {
		return 0, 0, 0, false
	}
	threads, err := strconv.ParseUint(threadsPart, 10, 8)
	if err != nil || threads == 0 {
		return 0, 0, 0, false
	}

	return uint32(memory), uint32(time), uint8(threads), true
}
