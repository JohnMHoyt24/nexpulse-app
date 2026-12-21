package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Passwords are hashed, not encrypted: a hash is one-way, so the plain
// password is never stored and can't be recovered, even by us. Argon2id is
// the algorithm OWASP and RFC 9106 recommend first; it needs a lot of memory
// per guess, which makes cracking with GPUs or ASICs expensive.
const (
	argonMemoryKiB   = 64 * 1024 // 64 MiB per hash (RFC 9106 second recommended option)
	argonIterations  = 3
	argonParallelism = 2
	argonSaltBytes   = 16
	argonKeyBytes    = 32

	// maxConcurrentHashes caps simultaneous hashes so a burst of logins can't
	// use more than maxConcurrentHashes × argonMemoryKiB of memory.
	// SECURITY: this guards against memory-exhaustion DoS; don't remove it.
	maxConcurrentHashes = 4

	// maxPasswordBytes bounds the hash input. Signup already limits passwords
	// to maxPasswordRunes, which is at most 4 × 128 bytes of UTF-8.
	maxPasswordBytes = 512

	// Bounds on settings read back from a stored hash. A corrupt or tampered
	// row must not be able to make us allocate gigabytes or spin for minutes.
	maxStoredMemoryKiB   = 256 * 1024
	maxStoredIterations  = 10
	maxStoredParallelism = 16
	minStoredSaltBytes   = 8
	maxStoredSaltBytes   = 64
	minStoredKeyBytes    = 16
	maxStoredKeyBytes    = 64
)

var (
	// ErrMalformedHash means a stored password hash couldn't be parsed or had
	// settings outside the accepted bounds.
	ErrMalformedHash = errors.New("malformed password hash")

	// ErrPasswordTooLong means the password exceeds maxPasswordBytes.
	ErrPasswordTooLong = errors.New("password too long")
)

// argonParams are the Argon2id settings a hash was made with. They are saved
// in every stored hash so they can be raised later without breaking old ones.
type argonParams struct {
	memoryKiB   uint32
	iterations  uint32
	parallelism uint8
	saltBytes   uint32
	keyBytes    uint32
}

// hashParams are the settings new hashes use. It is a variable only so tests
// can lower it to stay fast; production code never changes it.
var hashParams = argonParams{
	memoryKiB:   argonMemoryKiB,
	iterations:  argonIterations,
	parallelism: argonParallelism,
	saltBytes:   argonSaltBytes,
	keyBytes:    argonKeyBytes,
}

// hashSlots is a semaphore limiting concurrent Argon2 computations.
var hashSlots = make(chan struct{}, maxConcurrentHashes)

// HashPassword returns an Argon2id hash of password in PHC string format:
//
//	$argon2id$v=19$m=65536,t=3,p=2$<base64 salt>$<base64 hash>
//
// It waits for a free hashing slot, and returns ctx's error if ctx ends first.
func HashPassword(ctx context.Context, password string) (string, error) {
	if len(password) > maxPasswordBytes {
		return "", ErrPasswordTooLong
	}

	salt := make([]byte, hashParams.saltBytes)
	// crypto/rand.Read never returns an error; it crashes the program if
	// the OS can't supply randomness.
	_, _ = rand.Read(salt)

	key, err := deriveKey(ctx, password, salt, hashParams)
	if err != nil {
		return "", err
	}
	return encodeHash(hashParams, salt, key), nil
}

// VerifyPassword reports whether password matches the stored hash encoded.
// needsRehash is true when encoded was made with weaker settings than
// hashParams, so the caller can store a fresh hash after a successful login.
// err is ErrMalformedHash for an unparseable hash, or ctx's error.
func VerifyPassword(ctx context.Context, password, encoded string) (match, needsRehash bool, err error) {
	params, salt, want, err := decodeHash(encoded)
	if err != nil {
		return false, false, err
	}
	if len(password) > maxPasswordBytes {
		return false, false, nil
	}

	got, err := deriveKey(ctx, password, salt, params)
	if err != nil {
		return false, false, err
	}
	// SECURITY: constant-time comparison, so timing reveals nothing about
	// how much of the hash matched.
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false, nil
	}

	weaker := params.memoryKiB < hashParams.memoryKiB ||
		params.iterations < hashParams.iterations ||
		params.keyBytes < hashParams.keyBytes
	return true, weaker, nil
}

// deriveKey runs Argon2id once a hashing slot is free.
func deriveKey(ctx context.Context, password string, salt []byte, p argonParams) ([]byte, error) {
	select {
	case hashSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-hashSlots }()

	return argon2.IDKey([]byte(password), salt, p.iterations, p.memoryKiB, p.parallelism, p.keyBytes), nil
}

func encodeHash(p argonParams, salt, key []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memoryKiB, p.iterations, p.parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key))
}

// decodeHash parses a PHC string made by encodeHash and checks its settings
// against the maxStored*/minStored* bounds.
func decodeHash(encoded string) (argonParams, []byte, []byte, error) {
	// "$argon2id$v=19$m=…,t=…,p=…$salt$hash" splits into 6 parts, the first empty.
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return argonParams{}, nil, nil, ErrMalformedHash
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return argonParams{}, nil, nil, ErrMalformedHash
	}

	var p argonParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memoryKiB, &p.iterations, &p.parallelism); err != nil {
		return argonParams{}, nil, nil, ErrMalformedHash
	}
	// Sscanf ignores trailing text, so re-encode to reject anything extra.
	if parts[3] != fmt.Sprintf("m=%d,t=%d,p=%d", p.memoryKiB, p.iterations, p.parallelism) {
		return argonParams{}, nil, nil, ErrMalformedHash
	}

	salt, err := base64.RawStdEncoding.Strict().DecodeString(parts[4])
	if err != nil {
		return argonParams{}, nil, nil, ErrMalformedHash
	}
	key, err := base64.RawStdEncoding.Strict().DecodeString(parts[5])
	if err != nil {
		return argonParams{}, nil, nil, ErrMalformedHash
	}
	p.saltBytes = uint32(len(salt))
	p.keyBytes = uint32(len(key))

	if p.memoryKiB == 0 || p.memoryKiB > maxStoredMemoryKiB ||
		p.iterations == 0 || p.iterations > maxStoredIterations ||
		p.parallelism == 0 || p.parallelism > maxStoredParallelism ||
		p.saltBytes < minStoredSaltBytes || p.saltBytes > maxStoredSaltBytes ||
		p.keyBytes < minStoredKeyBytes || p.keyBytes > maxStoredKeyBytes {
		return argonParams{}, nil, nil, ErrMalformedHash
	}
	return p, salt, key, nil
}
