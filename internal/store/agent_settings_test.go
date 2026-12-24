package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateAgentSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	for _, migration := range migrations[:12] {
		_, err = db.Exec(migration)
		must(t, err)
	}
	_, err = db.Exec(`PRAGMA user_version=12;
		INSERT INTO ssh_profiles (id, name, host, port, username, auth_type, password, key_path)
		VALUES ('p', 'name', 'example', 22, 'user', 'key', '', '');
		INSERT INTO settings (key, value) VALUES ('agent.live','one'), ('agent.known','two'),
			('agent.unmatched','three'), ('agent.quick','four');`)
	must(t, err)
	must(t, db.Close())

	s, err := Open(path, NewMemorySecrets())
	must(t, err)
	defer s.Close()
	p, err := s.LegacyAgentProfile("p")
	must(t, err)
	if p.ID != "p" || p.Username != "user" {
		t.Fatal("legacy profile not found")
	}
	if got, err := s.GetAgentSetting("p", "live"); err != nil || got != "one" {
		t.Fatal("legacy setting was not retained on first use", err)
	}
	must(t, s.BindLegacyAgentSettings("p", []string{"known", "missing"}))
	must(t, s.DeleteSSHProfile("p"))
	for _, key := range []string{"agent.live", "agent.known"} {
		if raw, err := s.GetSetting(key); err != nil || raw != "" {
			t.Fatal("legacy setting survived deletion", err)
		}
	}
	must(t, s.SaveSSHProfile(p))
	if got, err := s.GetAgentSetting("p", "unmatched"); err != nil || got != "" {
		t.Fatal("reimported profile inherited a stale grant", err)
	}
	if got, err := s.GetAgentSetting("", "quick"); err != nil || got != "four" {
		t.Fatal("quick connection changed", err)
	}
}

func TestAgentSettingDeleteRollback(t *testing.T) {
	s, _, _ := openTest(t)
	must(t, s.SaveSSHProfile(SSHProfile{ID: "p", Host: "example"}))
	must(t, s.SetAgentSetting("p", "host", "prefs"))
	_, err := s.db.Exec(`CREATE TRIGGER fail_delete BEFORE DELETE ON settings
		BEGIN SELECT RAISE(ABORT, 'fixture failure'); END;`)
	must(t, err)
	if err := s.DeleteSSHProfile("p"); err == nil {
		t.Fatal("failed settings cleanup did not abort profile deletion")
	}
	_, err = s.GetSSHProfile("p")
	must(t, err)
	if got, err := s.GetAgentSetting("p", "host"); err != nil || got != "prefs" {
		t.Fatal("lost agent settings on failed delete", err)
	}
}
