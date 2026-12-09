package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	pw := "correct-horse-battery-staple"
	hash1, err := HashPassword(pw)
	if err != nil {
		t.Fatalf("HashPassword error: %v", err)
	}
	hash2, err := HashPassword(pw)
	if err != nil {
		t.Fatalf("HashPassword second error: %v", err)
	}

	if !strings.HasPrefix(hash1, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("unexpected PHC format: %q", hash1)
	}
	if hash1 == hash2 {
		t.Fatalf("expected unique salts per hash, got identical outputs")
	}

	ok, err := VerifyPassword(pw, hash1)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword valid = (%v, %v), want (true, nil)", ok, err)
	}

	ok, err = VerifyPassword("wrong-password", hash1)
	if err != nil {
		t.Fatalf("VerifyPassword wrong password returned unexpected err: %v", err)
	}
	if ok {
		t.Fatalf("VerifyPassword matched wrong password")
	}

	// Tamper with digest
	tampered := hash1[:len(hash1)-2] + "AA"
	if tampered == hash1 {
		tampered = hash1[:len(hash1)-2] + "BB"
	}
	ok, err = VerifyPassword(pw, tampered)
	if err == nil && ok {
		t.Fatalf("VerifyPassword matched tampered hash")
	}
}

func TestVerifyPasswordMalformed(t *testing.T) {
	cases := []string{
		"",
		"plaintext",
		"$bcrypt$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA",
		"$argon2id$v=18$m=65536,t=3,p=2$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=0,t=3,p=2$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=65536,t=3,p=2$!!!$aGFzaA",
	}
	for _, c := range cases {
		ok, err := VerifyPassword("password123", c)
		if err == nil || ok {
			t.Fatalf("expected error for malformed hash %q, got (%v, %v)", c, ok, err)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if err := ValidatePassword("12345678"); err != nil {
		t.Fatalf("expected valid 8-char password, got %v", err)
	}

	for _, bad := range []string{"", "        ", "short", strings.Repeat("a", 257)} {
		err := ValidatePassword(bad)
		if !errors.Is(err, ErrWeakPassword) {
			t.Fatalf("expected ErrWeakPassword for %q, got %v", bad, err)
		}
	}
}
