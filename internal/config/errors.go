package config

import "errors"

// ErrJWTSecretTooShort indicates a signing key below 32 bytes.
var ErrJWTSecretTooShort = errors.New("JWT_SECRET must contain at least 32 bytes")
