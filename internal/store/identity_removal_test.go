package store

import (
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

type identityFaults struct {
	*MemorySecrets
	fault string
}

func (s identityFaults) Get(key string) (string, error) {
	if s.fault == "read" && key == identSecretKey("i") {
		return "", errors.New("private provider details")
	}
	return s.MemorySecrets.Get(key)
}

func (s identityFaults) Set(key, value string) error {
	if key == sshSecretKey("c") {
		switch s.fault {
		case "write":
			return errors.New("private provider details")
		case "verify":
			return nil // Report success without storing anything.
		}
	}
	return s.MemorySecrets.Set(key, value)
}

func (s identityFaults) Delete(key string) error {
	if s.fault == "cleanup" && key == identSecretKey("i") {
		return errors.New("private provider details")
	}
	return s.MemorySecrets.Delete(key)
}

func TestIdentityRemovalFailure(t *testing.T) {
	for _, mode := range []string{"read", "write", "verify", "database", "cleanup"} {
		t.Run(mode, func(t *testing.T) {
			s, mem, _ := openTest(t)
			password, old := rand.Text(), rand.Text()
			must(t, s.SaveIdentity(Identity{ID: "i", Name: "login", Username: "shared", Password: password}))
			hosts := []string{"a", "b", "c"}
			for _, id := range hosts {
				must(t, s.SaveSSHProfile(SSHProfile{ID: id, Host: "localhost", Name: id, IdentityID: "i"}))
			}
			// A host may still have its own password from before linking.
			must(t, mem.Set(sshSecretKey("a"), old))
			s.secrets = identityFaults{mem, mode}
			if mode == "database" {
				_, err := s.db.Exec(`CREATE TRIGGER reject_removal BEFORE DELETE ON identities
					BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`)
				must(t, err)
			}
			err := s.DeleteIdentity("i")
			if err == nil || strings.Contains(err.Error(), "private provider details") {
				t.Fatal("expected a safe deletion error")
			}
			if source, err := mem.Get(identSecretKey("i")); err != nil || source != password {
				t.Fatal("lost original password")
			}
			s.secrets = mem
			if mode != "cleanup" {
				if !s.identityExists("i") {
					t.Fatal("identity removed after failed transfer")
				}
				for _, id := range hosts {
					p, err := s.GetSSHProfile(id)
					must(t, err)
					if p.IdentityID != "i" {
						t.Fatal("partially detached hosts")
					}
					got, err := mem.Get(sshSecretKey(id))
					if id == "a" && (err != nil || got != old) || id != "a" && !errors.Is(err, ErrSecretNotFound) {
						t.Fatal("previous host secret was not restored")
					}
				}
				if mode == "database" {
					_, err := s.db.Exec("DROP TRIGGER reject_removal")
					must(t, err)
				}
				must(t, s.DeleteIdentity("i"))
				if _, err := mem.Get(identSecretKey("i")); !errors.Is(err, ErrSecretNotFound) {
					t.Fatal("old secret retained after successful retry")
				}
			}
			if s.identityExists("i") {
				t.Fatal("identity still linked after commit")
			}
			for _, id := range hosts {
				p, err := s.GetSSHProfile(id)
				must(t, err)
				got, err := s.SSHPassword(id)
				if err != nil || got != password || p.IdentityID != "" || p.Username != "shared" {
					t.Fatal("incomplete host after commit")
				}
			}
		})
	}
}

func TestIdentityRemovalWithoutPassword(t *testing.T) {
	s, _, _ := openTest(t)
	must(t, s.SaveIdentity(Identity{ID: "key", Username: "u", AuthType: "key", KeyPath: "fixture"}))
	must(t, s.SaveSSHProfile(SSHProfile{ID: "h", Host: "localhost", IdentityID: "key"}))
	must(t, s.DeleteIdentity("key"))
	p, err := s.GetSSHProfile("h")
	must(t, err)
	if p.IdentityID != "" || p.HasPassword || p.KeyPath != "fixture" {
		t.Fatal("key-only identity not transferred")
	}
}
