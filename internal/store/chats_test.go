package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestEncryptedChatHistory(t *testing.T) {
	s, keys, path := openTest(t)
	exchange := []ChatMessage{{"user", "private fixture question"}, {"assistant", "private fixture answer"}}
	must(t, s.SaveChat("", "host", "one", "codex", "", exchange))
	must(t, s.SaveChat("", "host", "one", "codex", "", exchange))
	must(t, s.SaveChat("", "host", "two", "claude", "reference", nil))
	if s.SaveChat("", "host", "two", "claude", "reference", exchange) == nil {
		t.Fatal("remote chat accepted local text")
	}
	if s.SaveChat("", "other", "one", "codex", "", exchange) == nil {
		t.Fatal("chat changed host")
	}
	if s.SaveChat("", "host", "one", "claude", "ref", nil) == nil {
		t.Fatal("chat changed agent")
	}
	must(t, s.Close())
	data, err := os.ReadFile(path)
	must(t, err)
	for _, m := range exchange {
		if bytes.Contains(data, []byte(m.Text)) {
			t.Fatal("plaintext in chat database")
		}
	}
	s, err = Open(path, keys)
	must(t, err)
	defer s.Close()
	list, err := s.Chats("host")
	must(t, err)
	if len(list) != 2 {
		t.Fatal("expected both chats")
	}
	list, err = s.Chats("other")
	must(t, err)
	if len(list) != 0 {
		t.Fatal("chat visible to another host")
	}
	messages, err := s.LocalMessages("host", "one", "codex", 65536)
	must(t, err)
	if !slices.Equal(messages, append(exchange, exchange...)) {
		t.Fatal("conversation not restored")
	}
	must(t, s.DeleteChat("other", "one"))
	must(t, s.SaveChat("", "host", "another", "codex", "", exchange))
	_, err = s.db.Exec("UPDATE agent_turns SET chat_id='another' WHERE id=1")
	must(t, err)
	if _, err = s.LocalMessages("host", "another", "codex", 65536); err == nil {
		t.Fatal("accepted a turn moved between chats")
	}
	keyID, err := s.GetSetting("chat.key_id")
	must(t, err)
	must(t, keys.Delete("chat:"+keyID))
	if _, err = s.LocalMessages("host", "one", "codex", 65536); !errors.Is(err, ErrSecretNotFound) {
		t.Fatal("missing key did not fail closed")
	}
	if err = s.SaveChat("", "host", "one", "codex", "", exchange); err == nil {
		t.Fatal("replaced lost key")
	}
	must(t, s.DeleteChat("host", "one"))
	var count int
	must(t, s.db.QueryRow("SELECT count(*) FROM agent_turns WHERE chat_id='one'").Scan(&count))
	if count != 0 {
		t.Fatal("orphaned turns")
	}
}

func TestChatVaultAndProfileLifecycle(t *testing.T) {
	keys := NewMemorySecrets()
	vault := NewVault(keys)
	s, err := Open(filepath.Join(t.TempDir(), "history.db"), vault)
	must(t, err)
	defer s.Close()
	vault.SetKeyLister(s.SecretKeys)
	vault.SetEnabled(false)
	p := SSHProfile{ID: "p", Name: "test", Host: "example", Port: 22, Username: "test", AuthType: "key"}
	must(t, s.SaveSSHProfile(p))
	exchange := []ChatMessage{{"user", "fixture"}}
	must(t, s.SaveChat(p.ID, "host", "id", "claude", "", exchange))
	key := bytes.Repeat([]byte{1}, 32)
	must(t, vault.Enable(key))
	vault.Seal()
	if _, err = s.LocalMessages("host", "id", "claude", 1000); !errors.Is(err, ErrSecretLocked) {
		t.Fatal("vault did not lock chat key")
	}
	vault.Unseal(key)
	must(t, vault.Disable())
	messages, err := s.LocalMessages("host", "id", "claude", 1000)
	must(t, err)
	if !slices.Equal(messages, exchange) {
		t.Fatal("history lost during vault transition")
	}
	must(t, s.DeleteSSHProfile(p.ID))
	list, err := s.Chats("host")
	must(t, err)
	if len(list) != 0 {
		t.Fatal("profile left chat index behind")
	}
	if s.SaveChat(p.ID, "host", "id", "claude", "", exchange) == nil {
		t.Fatal("late save recreated a deleted profile's history")
	}
}
