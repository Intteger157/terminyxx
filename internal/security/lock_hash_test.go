package security

import (
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

func TestPasswordHashProfile(t *testing.T) {
	const prefix = "$argon2id$v=19$m=65536,t=3,p=4$"
	password := rand.Text()
	record, err := hashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	fields, ok := strings.CutPrefix(record, prefix)
	salt, key, sep := strings.Cut(fields, "$")
	if !ok || !sep || len(salt) != 22 || len(key) != 43 {
		t.Fatal("incompatible master password record")
	}
	if verified, err := verifyHash(record, password); err != nil || !verified {
		t.Fatal("valid record rejected")
	}
	for name, input := range map[string]string{
		"algorithm":       strings.Replace(record, "argon2id", "argon2ix", 1),
		"version":         strings.Replace(record, "v=19", "v=16", 1),
		"parameter order": strings.Replace(record, "t=3,p=4", "p=4,t=3", 1),
		"smaller memory":  strings.Replace(record, "65536", "32768", 1),
		"larger memory":   strings.Replace(record, "65536", "99999", 1),
		"zero time":       strings.Replace(record, "t=3", "t=0", 1),
		"larger time":     strings.Replace(record, "t=3", "t=9", 1),
		"zero threads":    strings.Replace(record, "p=4", "p=0", 1),
		"extra parameter": strings.Replace(record, "p=4", "p=4,x=1", 1),
		"bad separator":   prefix + salt + ":" + key,
		"shifted lengths": prefix + salt[:21] + "$A" + key,
		"empty salt":      prefix + "$" + key,
		"invalid salt":    prefix + "!" + salt[1:] + "$" + key,
		"salt tail bits":  prefix + salt[:21] + "B$" + key,
		"empty key":       prefix + salt + "$",
		"invalid key":     prefix + salt + "$!" + key[1:],
		"key tail bits":   record[:len(record)-1] + "B",
		"newline":         record[:len(record)-1] + "\n",
		"truncated":       record[:len(record)-1],
		"extra field":     record + "$",
		"oversized":       record + strings.Repeat("$", 1<<16),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := decodePasswordHash(input); !errors.Is(err, errInvalidHash) {
				t.Fatal("invalid lock record accepted")
			}
		})
	}
}

func TestInvalidLockRecordStaysLocked(t *testing.T) {
	password := rand.Text()
	record, err := hashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(record, "p=4", "p=0", 1)
	store := &memHash{v: broken}
	lock, err := NewLock(store, func(bool) { t.Fatal("unexpected lock state change") })
	if err != nil {
		t.Fatal(err)
	}
	vault, wrap := &memVault{}, &memWrap{}
	if err := lock.AttachVault(vault, wrap, nil); err != nil {
		t.Fatal(err)
	}
	for _, check := range []func() error{
		func() error { return lock.Verify(password) },
		func() error { return lock.Unlock(password) },
		func() error { return lock.SetPassword(password, "") },
		lock.UnlockVerified,
	} {
		if !errors.Is(check(), errInvalidHash) {
			t.Fatal("expected invalid master password record error")
		}
		if !lock.Locked() || !lock.Status().Configured || store.v != broken || vault.hasKey || wrap.v != "" {
			t.Fatal("invalid record changed the lock or vault")
		}
	}
}
