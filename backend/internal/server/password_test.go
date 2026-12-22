package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// useFastHashing lowers hashParams for the rest of the test so tests don't
// spend 64 MiB and real CPU time on every hash. Tests that call it must not
// run in parallel.
func useFastHashing(t *testing.T) {
	t.Helper()
	saved := hashParams
	hashParams = argonParams{memoryKiB: 64, iterations: 1, parallelism: 1, saltBytes: argonSaltBytes, keyBytes: argonKeyBytes}
	t.Cleanup(func() { hashParams = saved })
}

// TestHashPasswordFormat uses the real settings, to pin the stored format.
func TestHashPasswordFormat(t *testing.T) {
	hash, err := HashPassword(context.Background(), "correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	const wantPrefix = "$argon2id$v=19$m=65536,t=3,p=2$"
	if !strings.HasPrefix(hash, wantPrefix) {
		t.Errorf("hash = %q, want prefix %q", hash, wantPrefix)
	}
	if strings.Contains(hash, "horse") {
		t.Errorf("hash %q contains part of the password", hash)
	}

	match, needsRehash, err := VerifyPassword(context.Background(), "correct horse battery staple", hash)
	if err != nil || !match || needsRehash {
		t.Errorf("VerifyPassword = (%v, %v, %v), want (true, false, nil)", match, needsRehash, err)
	}
}

func TestVerifyPassword(t *testing.T) {
	useFastHashing(t)
	ctx := context.Background()

	const password = "s3cret pass phrase"
	hash, err := HashPassword(ctx, password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	tests := []struct {
		name      string
		password  string
		wantMatch bool
	}{
		{"correct password", password, true},
		{"wrong password", "s3cret pass phrasE", false},
		{"empty password", "", false},
		{"password with trailing space is different", password + " ", false},
		{"over the byte limit", strings.Repeat("a", maxPasswordBytes+1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match, _, err := VerifyPassword(ctx, tt.password, hash)
			if err != nil {
				t.Fatalf("VerifyPassword: %v", err)
			}
			if match != tt.wantMatch {
				t.Errorf("match = %v, want %v", match, tt.wantMatch)
			}
		})
	}
}

func TestHashPasswordUsesFreshSalt(t *testing.T) {
	useFastHashing(t)
	ctx := context.Background()

	first, err := HashPassword(ctx, "same password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	second, err := HashPassword(ctx, "same password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if first == second {
		t.Error("two hashes of the same password are identical; salt is not random")
	}
}

func TestHashPasswordTooLong(t *testing.T) {
	if _, err := HashPassword(context.Background(), strings.Repeat("a", maxPasswordBytes+1)); !errors.Is(err, ErrPasswordTooLong) {
		t.Errorf("err = %v, want ErrPasswordTooLong", err)
	}
}

func TestHashPasswordHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Fill every slot so HashPassword has to wait, and see ctx end.
	for range maxConcurrentHashes {
		hashSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range maxConcurrentHashes {
			<-hashSlots
		}
	})

	if _, err := HashPassword(ctx, "a password"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestVerifyPasswordNeedsRehash(t *testing.T) {
	useFastHashing(t)
	ctx := context.Background()

	weak, err := HashPassword(ctx, "a password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}

	// Raise the current settings: the stored hash is now weaker.
	hashParams.iterations++

	match, needsRehash, err := VerifyPassword(ctx, "a password", weak)
	if err != nil || !match {
		t.Fatalf("VerifyPassword = (%v, _, %v), want a match", match, err)
	}
	if !needsRehash {
		t.Error("needsRehash = false for a hash made with fewer iterations")
	}
}

func TestVerifyPasswordMalformedHash(t *testing.T) {
	salt := base64.RawStdEncoding.EncodeToString(make([]byte, 16))
	key := base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	valid := func(params string) string {
		return fmt.Sprintf("$argon2id$v=19$%s$%s$%s", params, salt, key)
	}

	tests := []struct {
		name string
		hash string
	}{
		{"empty", ""},
		{"plain text", "hunter2"},
		{"wrong algorithm", strings.Replace(valid("m=64,t=1,p=1"), "argon2id", "argon2i", 1)},
		{"wrong version", strings.Replace(valid("m=64,t=1,p=1"), "v=19", "v=16", 1)},
		{"missing field", fmt.Sprintf("$argon2id$v=19$m=64,t=1,p=1$%s", salt)},
		{"extra field", valid("m=64,t=1,p=1") + "$extra"},
		{"bad params", valid("m=x,t=1,p=1")},
		{"trailing text after params", valid("m=64,t=1,p=1,x=2")},
		{"memory too large", valid(fmt.Sprintf("m=%d,t=1,p=1", maxStoredMemoryKiB+1))},
		{"zero iterations", valid("m=64,t=0,p=1")},
		{"too many iterations", valid(fmt.Sprintf("m=64,t=%d,p=1", maxStoredIterations+1))},
		{"zero parallelism", valid("m=64,t=1,p=0")},
		{"bad salt base64", fmt.Sprintf("$argon2id$v=19$m=64,t=1,p=1$!!!$%s", key)},
		{"bad hash base64", fmt.Sprintf("$argon2id$v=19$m=64,t=1,p=1$%s$!!!", salt)},
		{"salt too short", fmt.Sprintf("$argon2id$v=19$m=64,t=1,p=1$%s$%s", base64.RawStdEncoding.EncodeToString(make([]byte, 4)), key)},
		{"key too short", fmt.Sprintf("$argon2id$v=19$m=64,t=1,p=1$%s$%s", salt, base64.RawStdEncoding.EncodeToString(make([]byte, 8)))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match, _, err := VerifyPassword(context.Background(), "a password", tt.hash)
			if !errors.Is(err, ErrMalformedHash) {
				t.Errorf("err = %v, want ErrMalformedHash", err)
			}
			if match {
				t.Error("match = true for a malformed hash")
			}
		})
	}
}
