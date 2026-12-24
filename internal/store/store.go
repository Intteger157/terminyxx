package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
	"terminyxx/internal/rdp"
)

type SSHProfile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	AuthType string `json:"authType"`
	// Password is write-only: set it to store a new password (kept in the
	// OS keychain). Lists always return it empty; see HasPassword.
	Password      string `json:"password"`
	HasPassword   bool   `json:"hasPassword"`
	ClearPassword bool   `json:"clearPassword"`
	KeyPath       string `json:"keyPath"`
	FolderID      string `json:"folderId"`
	SortOrder     int    `json:"sortOrder"`
	// AllowLegacyAlgorithms lets this host use SHA-1 / CBC algorithms when
	// the global "modern algorithms only" setting is on.
	AllowLegacyAlgorithms bool `json:"allowLegacyAlgorithms"`
	// AgentForwarding forwards the local ssh-agent to this host (only when
	// the global setting allows agent forwarding).
	AgentForwarding bool `json:"agentForwarding"`
	// JumpProfileID is another saved host to connect through (ProxyJump).
	JumpProfileID string `json:"jumpProfileId"`
	// Tunnels are port forwards the user saved for this host.
	Tunnels []Tunnel `json:"tunnels"`
	// SFTPOnly marks a host that only offers SFTP (no shell): the UI opens the
	// file manager and never starts a terminal.
	SFTPOnly bool `json:"sftpOnly"`
	// IdentityID points to a saved Identity whose user, auth type, key and
	// password replace this host's own while it is set.
	IdentityID string `json:"identityId"`
	// Options are per-host terminal settings (JSON column, migration v10).
	Options HostOptions `json:"options"`
	// Proxy is how the TCP connection reaches the host (or its first jump
	// host): directly, through a SOCKS5 / HTTP CONNECT proxy or a local
	// command (ProxyCommand). JSON column, migration v12.
	Proxy ProxySettings `json:"proxy"`
	// X11Forwarding forwards X11 from the server to the local X server.
	X11Forwarding bool `json:"x11Forwarding"`
}

// ProxySettings is the proxy of one SSH host. The proxy password is kept in
// the keychain ("proxy:<host id>"), never here.
type ProxySettings struct {
	Type     string `json:"type"` // "" | "socks5" | "http" | "command"
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	// Password is write-only like SSHProfile.Password.
	Password      string `json:"password"`
	HasPassword   bool   `json:"hasPassword"`
	ClearPassword bool   `json:"clearPassword"`
	// Command is run through the shell with %h, %p, %r and %% replaced; its
	// stdin and stdout carry the SSH connection.
	Command string `json:"command"`
}

// HostOptions override app settings for one SSH host.
type HostOptions struct {
	// Color tags the host's tabs and panes ("" = none), e.g. red for production.
	Color string `json:"color"`
	// StartupCommands are typed into the shell after every login, one per line.
	StartupCommands string `json:"startupCommands"`
	// Encoding is the server's terminal charset ("" = UTF-8).
	Encoding string `json:"encoding"`
	// ThemeID is a terminal theme for this host ("" = the app's theme).
	ThemeID string `json:"themeId"`
}

// Tunnel is a saved port forward (same shape as connection.TunnelSpec).
type Tunnel struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	BindHost     string `json:"bindHost"`
	BindPort     int    `json:"bindPort"`
	DestHost     string `json:"destHost"`
	DestPort     int    `json:"destPort"`
	AutoStart    bool   `json:"autoStart"`
	AllowNetwork bool   `json:"allowNetwork"`
}

type Folder struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ParentID  string `json:"parentId"`
	Color     string `json:"color"`
	SortOrder int    `json:"sortOrder"`
}

type Store struct {
	db      *sql.DB
	secrets Secrets
	// Serializes profile writes with sync conflict checks and password migration.
	profileMu            sync.Mutex
	chatKeyMu            sync.Mutex
	legacyPasswordIssue  string
	legacyCleanupPending bool
}

// New opens the app database in the user's config directory.
func New(secrets Secrets) (*Store, error) {
	appDir, err := DataDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return nil, err
	}
	// Older versions created the folder 0755; it holds the database,
	// known_hosts and session recordings, so keep it private to the user.
	if err := os.Chmod(appDir, 0o700); err != nil {
		log.Printf("store: chmod %s: %v", appDir, err)
	}
	return Open(filepath.Join(appDir, "terminyxx.db"), secrets)
}

// DataDir is where the app keeps its database and known_hosts:
// $TERMINYXX_DATA_DIR if set (handy for development), else
// <user config dir>/terminyxx.
func DataDir() (string, error) {
	if dir := os.Getenv("TERMINYXX_DATA_DIR"); dir != "" {
		return dir, nil
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(configDir, "terminyxx"), nil
}

// Open opens (and migrates) the database at path.
func Open(path string, secrets Secrets) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: serialize writes, avoid SQLITE_BUSY
	s := &Store{db: db, secrets: secrets}
	// Legacy password fields can also be cleared when a profile is edited
	// or deleted, even if the keychain is unavailable for migration.
	if _, err := db.Exec("PRAGMA secure_delete=ON"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	restrictDBFiles(path)
	// The app initializes the vault after opening the store, then runs the
	// migration once it knows whether the vault needs an unlock.
	if _, usesVault := secrets.(*Vault); !usesVault {
		s.MoveLegacyPasswords()
	}
	return s, nil
}

// restrictDBFiles makes the database (and its journal files) readable by the
// current user only. Older versions left them at the umask default (0644).
func restrictDBFiles(path string) {
	if path == "" || path == ":memory:" || strings.HasPrefix(path, "file:") {
		return
	}
	for _, f := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		if err := os.Chmod(f, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("store: chmod %s: %v", f, err)
		}
	}
}

func (s *Store) Close() error {
	return s.db.Close()
}

// migrations[i] upgrades the schema from version i to i+1
// (PRAGMA user_version). Never edit a released migration; append a new one.
var migrations = []string{
	// v1: initial schema (also matches databases created before versioning).
	`
CREATE TABLE IF NOT EXISTS ssh_profiles (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL,
    auth_type TEXT NOT NULL DEFAULT 'password',
    password TEXT NOT NULL DEFAULT '',
    key_path TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS rdp_profiles (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    host TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 3389,
    username TEXT NOT NULL DEFAULT '',
    domain TEXT NOT NULL DEFAULT '',
    password TEXT NOT NULL DEFAULT '',
    width INTEGER NOT NULL DEFAULT 1920,
    height INTEGER NOT NULL DEFAULT 1080,
    fullscreen INTEGER NOT NULL DEFAULT 0
);`,
	// v2: folders and manual ordering.
	`
CREATE TABLE folders (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    parent_id TEXT NOT NULL DEFAULT '',
    color TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0
);
ALTER TABLE ssh_profiles ADD COLUMN folder_id TEXT NOT NULL DEFAULT '';
ALTER TABLE ssh_profiles ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rdp_profiles ADD COLUMN folder_id TEXT NOT NULL DEFAULT '';
ALTER TABLE rdp_profiles ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0;
UPDATE ssh_profiles SET sort_order = (SELECT COUNT(*) FROM ssh_profiles p2 WHERE p2.name < ssh_profiles.name);
UPDATE rdp_profiles SET sort_order = 1000 + (SELECT COUNT(*) FROM rdp_profiles p2 WHERE p2.name < rdp_profiles.name);`,
	// v3: app settings (key/value, values are JSON written by the frontend).
	`
CREATE TABLE settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);`,
	// v4: per-host SSH hardening overrides.
	`
ALTER TABLE ssh_profiles ADD COLUMN allow_legacy_algorithms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE ssh_profiles ADD COLUMN agent_forwarding INTEGER NOT NULL DEFAULT 0;`,
		// v5: RDP session options (JSON; empty = defaults).
		`
ALTER TABLE rdp_profiles ADD COLUMN options TEXT NOT NULL DEFAULT '';`,
		// v6: jump host and saved tunnels per SSH host.
		`
ALTER TABLE ssh_profiles ADD COLUMN jump_profile_id TEXT NOT NULL DEFAULT '';
ALTER TABLE ssh_profiles ADD COLUMN tunnels TEXT NOT NULL DEFAULT '';`,
		// v7: command snippets.
		`
CREATE TABLE snippets (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    command TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    grp TEXT NOT NULL DEFAULT '',
    execute INTEGER NOT NULL DEFAULT 1,
    sort_order INTEGER NOT NULL DEFAULT 0
);`,
	// v8: SFTP-only hosts (no shell).
	`
ALTER TABLE ssh_profiles ADD COLUMN sftp_only INTEGER NOT NULL DEFAULT 0;`,
	// v9: reusable identities (user + password or key) shared by hosts.
	`
CREATE TABLE identities (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    username TEXT NOT NULL DEFAULT '',
    auth_type TEXT NOT NULL DEFAULT 'password',
    key_path TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0
);
ALTER TABLE ssh_profiles ADD COLUMN identity_id TEXT NOT NULL DEFAULT '';`,
	// v10: per-host terminal options (color, startup commands, encoding, theme).
	`
ALTER TABLE ssh_profiles ADD COLUMN options TEXT NOT NULL DEFAULT '';`,
	// v11: saved Telnet and serial connections.
	`
CREATE TABLE stream_profiles (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    port INTEGER NOT NULL DEFAULT 23,
    device TEXT NOT NULL DEFAULT '',
    baud INTEGER NOT NULL DEFAULT 9600,
    data_bits INTEGER NOT NULL DEFAULT 8,
    parity TEXT NOT NULL DEFAULT 'none',
    stop_bits TEXT NOT NULL DEFAULT '1',
    folder_id TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0
);`,
	// v12: favorites, tags, notes and last use per host; proxies and X11
	// forwarding for SSH hosts; cloud inventories.
	`
CREATE TABLE host_meta (
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    favorite INTEGER NOT NULL DEFAULT 0,
    tags TEXT NOT NULL DEFAULT '',
    notes TEXT NOT NULL DEFAULT '',
    last_used INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (kind, id)
);
ALTER TABLE ssh_profiles ADD COLUMN proxy TEXT NOT NULL DEFAULT '';
ALTER TABLE ssh_profiles ADD COLUMN x11_forwarding INTEGER NOT NULL DEFAULT 0;
CREATE TABLE inventories (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    config TEXT NOT NULL DEFAULT '',
    folder_id TEXT NOT NULL DEFAULT '',
    last_sync INTEGER NOT NULL DEFAULT 0,
    sort_order INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE inventory_hosts (
    inventory_id TEXT NOT NULL,
    external_id TEXT NOT NULL,
    host_kind TEXT NOT NULL,
    host_id TEXT NOT NULL,
    PRIMARY KEY (inventory_id, external_id)
);`,
	// v13: associate local agent permissions with their saved SSH profile.
	// A reimported ID must never inherit an unclaimed pre-v13 grant.
	`
ALTER TABLE settings ADD COLUMN ssh_profile_id TEXT;
ALTER TABLE ssh_profiles ADD COLUMN legacy_agent_settings INTEGER NOT NULL DEFAULT 0;
UPDATE ssh_profiles SET legacy_agent_settings=1 WHERE EXISTS (SELECT 1 FROM settings WHERE key GLOB 'agent.*');
CREATE TRIGGER delete_ssh_agent_settings AFTER DELETE ON ssh_profiles
BEGIN
    DELETE FROM settings WHERE ssh_profile_id = OLD.id AND OLD.id <> '';
END;`,
	// v14: host-bound references and encrypted local chat turns.
	`
CREATE TABLE agent_chats (
    id TEXT PRIMARY KEY,
    host_id TEXT NOT NULL,
    profile_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    remote_id TEXT NOT NULL,
    updated INTEGER NOT NULL
);
CREATE INDEX agent_chats_by_host ON agent_chats(host_id, updated DESC);
CREATE TABLE agent_turns (
    id INTEGER PRIMARY KEY,
    chat_id TEXT NOT NULL,
    ciphertext BLOB NOT NULL
);
CREATE INDEX agent_turns_by_chat ON agent_turns(chat_id, id);
CREATE TRIGGER delete_ssh_chats AFTER DELETE ON ssh_profiles
BEGIN
    DELETE FROM agent_chats WHERE profile_id = OLD.id AND OLD.id <> '';
END;
CREATE TRIGGER delete_chat_turns AFTER DELETE ON agent_chats
BEGIN
    DELETE FROM agent_turns WHERE chat_id = OLD.id;
END;`,
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for v := version; v < len(migrations); v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// --- SSH profiles ---

const sshColumns = `id, name, host, port, username, auth_type, password, key_path, folder_id, sort_order, allow_legacy_algorithms, agent_forwarding, jump_profile_id, tunnels, sftp_only, identity_id, options, proxy, x11_forwarding`

func scanSSH(row interface{ Scan(...any) error }) (SSHProfile, string, error) {
	var p SSHProfile
	var dbPassword string
	var legacy, agentFwd, sftpOnly, x11 int
	var tunnels, options, proxy string
	err := row.Scan(&p.ID, &p.Name, &p.Host, &p.Port, &p.Username, &p.AuthType, &dbPassword, &p.KeyPath, &p.FolderID, &p.SortOrder, &legacy, &agentFwd, &p.JumpProfileID, &tunnels, &sftpOnly, &p.IdentityID, &options, &proxy, &x11)
	p.SFTPOnly = sftpOnly == 1
	p.X11Forwarding = x11 == 1
	if proxy != "" {
		_ = json.Unmarshal([]byte(proxy), &p.Proxy)
	}
	if options != "" {
		_ = json.Unmarshal([]byte(options), &p.Options)
	}
	p.Tunnels = []Tunnel{}
	if tunnels != "" {
		_ = json.Unmarshal([]byte(tunnels), &p.Tunnels)
	}
	p.AllowLegacyAlgorithms = legacy == 1
	p.AgentForwarding = agentFwd == 1
	return p, dbPassword, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) ListSSHProfiles() ([]SSHProfile, error) {
	rows, err := s.db.Query(`SELECT ` + sshColumns + ` FROM ssh_profiles ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	profiles := []SSHProfile{}
	for rows.Next() {
		p, dbPassword, err := scanSSH(rows)
		if err != nil {
			return nil, err
		}
		p.HasPassword = dbPassword != "" || s.hasSecret(p.ID)
		p.Proxy.HasPassword = p.Proxy.Type != "" && s.hasSecretKey(proxySecretKey(p.ID))
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // one connection only: release it before reading identities
	for i := range profiles {
		s.applyIdentity(&profiles[i])
	}
	return profiles, nil
}

func (s *Store) hasSecret(id string) bool {
	return s.hasSecretKey(sshSecretKey(id))
}

// hasSecretKey checks for an entry; a Vault answers without the data key, so
// the lists are right even while the app is locked.
func (s *Store) hasSecretKey(key string) bool {
	if s.secrets == nil {
		return false
	}
	if h, ok := s.secrets.(interface{ Has(string) bool }); ok {
		return h.Has(key)
	}
	_, err := s.secrets.Get(key)
	return err == nil
}

// SecretKeys lists the keychain keys of every profile (for re-sealing).
func (s *Store) SecretKeys() ([]string, error) {
	var keys []string
	for _, q := range []struct{ sql, prefix string }{
		{`SELECT id FROM ssh_profiles`, "ssh:"},
		{`SELECT id FROM rdp_profiles`, "rdp:"},
		{`SELECT id FROM identities`, "ident:"},
		{`SELECT id FROM ssh_profiles WHERE proxy != ''`, "proxy:"},
		{`SELECT id FROM inventories`, "inv:"},
		{`SELECT value FROM settings WHERE key='chat.key_id'`, "chat:"},
	} {
		rows, err := s.db.Query(q.sql)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				keys = append(keys, q.prefix+id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// SSHPassword returns the stored password for a profile ("" if none); for a
// host that uses an identity, the identity's password.
func (s *Store) SSHPassword(id string) (string, error) {
	var identityID string
	if err := s.db.QueryRow(`SELECT identity_id FROM ssh_profiles WHERE id = ?`, id).Scan(&identityID); err == nil && identityID != "" && s.identityExists(identityID) {
		return s.IdentityPassword(identityID)
	}
	if s.secrets != nil {
		v, err := s.secrets.Get(sshSecretKey(id))
		if err == nil {
			return v, nil
		}
		if !errors.Is(err, ErrSecretNotFound) {
			log.Printf("store: keychain read failed: %v", err)
		}
	}
	var pw string
	err := s.db.QueryRow(`SELECT password FROM ssh_profiles WHERE id = ?`, id).Scan(&pw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return pw, err
}

func (s *Store) SaveSSHProfile(p SSHProfile) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	return s.saveSSHProfile(p)
}

// AddSSHTunnel appends a tunnel without rewriting the profile or its credentials.
func (s *Store) AddSSHTunnel(profileID string, tunnel Tunnel) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var raw string
	if err := tx.QueryRow("SELECT tunnels FROM ssh_profiles WHERE id = ?", profileID).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("the saved SSH profile no longer exists")
		}
		return err
	}
	var tunnels []Tunnel
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &tunnels); err != nil {
			return fmt.Errorf("read saved tunnels: %w", err)
		}
	}
	for _, saved := range tunnels {
		if saved.ID == tunnel.ID {
			return nil
		}
	}
	encoded, err := json.Marshal(append(tunnels, tunnel))
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE ssh_profiles SET tunnels = ? WHERE id = ?", string(encoded), profileID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) saveSSHProfile(p SSHProfile) error {
	var exists bool
	var sortOrder int
	err := s.db.QueryRow(`SELECT sort_order FROM ssh_profiles WHERE id = ?`, p.ID).Scan(&sortOrder)
	switch {
	case err == nil:
		exists = true
	case errors.Is(err, sql.ErrNoRows):
		sortOrder = s.nextHostOrder(p.FolderID)
	default:
		return err
	}

	if p.IdentityID != "" && !s.identityExists(p.IdentityID) {
		p.IdentityID = ""
	}
	if p.IdentityID != "" {
		// The identity owns the password; the host's own one is left alone.
		p.Password, p.ClearPassword = "", false
	}

	// The password goes to the keychain only. If that fails the save fails:
	// a password is never written to the database in plain text.
	dbPassword := ""
	if p.Password != "" {
		if err := s.storeSecret(sshSecretKey(p.ID), p.Password); err != nil {
			return err
		}
	}

	if p.JumpProfileID == p.ID {
		p.JumpProfileID = ""
	}
	if p.Tunnels == nil {
		p.Tunnels = []Tunnel{}
	}
	tunnelsJSON, err := json.Marshal(p.Tunnels)
	if err != nil {
		return err
	}
	optionsJSON, err := json.Marshal(p.Options)
	if err != nil {
		return err
	}
	switch {
	case p.Proxy.Password != "":
		if err := s.storeSecret(proxySecretKey(p.ID), p.Proxy.Password); err != nil {
			return err
		}
	case p.Proxy.ClearPassword || p.Proxy.Type == "" || p.Proxy.Type == "command":
		if s.secrets != nil {
			_ = s.secrets.Delete(proxySecretKey(p.ID))
		}
	}
	proxy := p.Proxy
	proxy.Password, proxy.HasPassword, proxy.ClearPassword = "", false, false
	proxyJSON := ""
	if proxy.Type != "" {
		b, err := json.Marshal(proxy)
		if err != nil {
			return err
		}
		proxyJSON = string(b)
	}

	if exists {
		_, err = s.db.Exec(`
UPDATE ssh_profiles SET name=?, host=?, port=?, username=?, auth_type=?, key_path=?, folder_id=?,
    allow_legacy_algorithms=?, agent_forwarding=?, jump_profile_id=?, tunnels=?, sftp_only=?, identity_id=?, options=?, proxy=?, x11_forwarding=?
WHERE id=?`, p.Name, p.Host, p.Port, p.Username, p.AuthType, p.KeyPath, p.FolderID,
			boolInt(p.AllowLegacyAlgorithms), boolInt(p.AgentForwarding), p.JumpProfileID, string(tunnelsJSON), boolInt(p.SFTPOnly), p.IdentityID, string(optionsJSON), proxyJSON, boolInt(p.X11Forwarding), p.ID)
		if err != nil {
			return err
		}
		switch {
		case p.Password != "":
			_, err = s.db.Exec(`UPDATE ssh_profiles SET password=? WHERE id=?`, dbPassword, p.ID)
		case p.ClearPassword:
			s.deleteSecret(p.ID)
			_, err = s.db.Exec(`UPDATE ssh_profiles SET password='' WHERE id=?`, p.ID)
		}
		return err
	}

	_, err = s.db.Exec(`INSERT INTO ssh_profiles (`+sshColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Host, p.Port, p.Username, p.AuthType, dbPassword, p.KeyPath, p.FolderID, sortOrder,
		boolInt(p.AllowLegacyAlgorithms), boolInt(p.AgentForwarding), p.JumpProfileID, string(tunnelsJSON), boolInt(p.SFTPOnly), p.IdentityID, string(optionsJSON), proxyJSON, boolInt(p.X11Forwarding))
	return err
}

// ErrNoSecureStorage means the OS keychain refused or is missing, so the
// password was not saved anywhere.
var ErrNoSecureStorage = errors.New("the OS keychain is unavailable, so the password was not saved")

func (s *Store) storeSecret(key, value string) error {
	if s.secrets == nil {
		return ErrNoSecureStorage
	}
	if err := s.secrets.Set(key, value); err != nil {
		log.Printf("store: keychain write failed: %v", err)
		return fmt.Errorf("%w (%v)", ErrNoSecureStorage, err)
	}
	return nil
}

func (s *Store) deleteSecret(id string) {
	if s.secrets != nil {
		_ = s.secrets.Delete(sshSecretKey(id))
	}
}

func (s *Store) DeleteSSHProfile(id string) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	// The trigger removes all agent settings in the same statement. Leave
	// credentials and metadata intact if that statement fails.
	if _, err := s.db.Exec(`DELETE FROM ssh_profiles WHERE id = ?`, id); err != nil {
		return err
	}
	s.deleteSecret(id)
	if s.secrets != nil {
		_ = s.secrets.Delete(proxySecretKey(id))
	}
	s.deleteMeta(KindSSH, id)
	return nil
}

func (s *Store) GetSSHProfile(id string) (SSHProfile, error) {
	p, dbPassword, err := scanSSH(s.db.QueryRow(`SELECT `+sshColumns+` FROM ssh_profiles WHERE id = ?`, id))
	if err != nil {
		return p, fmt.Errorf("get ssh profile: %w", err)
	}
	p.HasPassword = dbPassword != "" || s.hasSecret(p.ID)
	p.Proxy.HasPassword = p.Proxy.Type != "" && s.hasSecretKey(proxySecretKey(p.ID))
	s.applyIdentity(&p)
	return p, nil
}

// --- RDP profiles ---

const rdpColumns = `id, name, host, port, username, domain, password, width, height, fullscreen, folder_id, sort_order, options`

func rdpSecretKey(id string) string { return "rdp:" + id }

func scanRDP(row interface{ Scan(...any) error }) (rdp.RDPProfile, error) {
	var p rdp.RDPProfile
	var fullscreen int
	var options string
	err := row.Scan(&p.ID, &p.Name, &p.Host, &p.Port, &p.Username, &p.Domain, &p.Password, &p.Width, &p.Height, &fullscreen, &p.FolderID, &p.SortOrder, &options)
	p.Fullscreen = fullscreen == 1
	p.Options = rdp.DefaultOptions()
	if options != "" {
		if json.Unmarshal([]byte(options), &p.Options) != nil {
			p.Options = rdp.DefaultOptions()
		}
	}
	if p.Options.DrivePaths == nil {
		p.Options.DrivePaths = []string{}
	}
	return p, err
}

// fillRDPPassword blanks the password (write-only for the UI) and flags
// whether one is stored. With reveal it returns the real value instead.
func (s *Store) fillRDPPassword(p *rdp.RDPProfile, reveal bool) {
	dbPassword := p.Password
	p.Password = ""
	if !reveal {
		p.HasPassword = dbPassword != "" || s.hasSecretKey(rdpSecretKey(p.ID))
		return
	}
	stored := ""
	if s.secrets != nil {
		if v, err := s.secrets.Get(rdpSecretKey(p.ID)); err == nil {
			stored = v
		}
	}
	if stored == "" {
		stored = dbPassword
	}
	p.HasPassword = stored != ""
	p.Password = stored
}

func (s *Store) ListRDPProfiles() ([]rdp.RDPProfile, error) {
	rows, err := s.db.Query(`SELECT ` + rdpColumns + ` FROM rdp_profiles ORDER BY sort_order, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	profiles := []rdp.RDPProfile{}
	for rows.Next() {
		p, err := scanRDP(rows)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range profiles {
		s.fillRDPPassword(&profiles[i], false)
	}
	return profiles, nil
}

func (s *Store) SaveRDPProfile(p rdp.RDPProfile) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	return s.saveRDPProfile(p)
}

func (s *Store) saveRDPProfile(p rdp.RDPProfile) error {
	fullscreen := 0
	if p.Fullscreen {
		fullscreen = 1
	}
	var sortOrder int
	var oldPassword string
	err := s.db.QueryRow(`SELECT sort_order, password FROM rdp_profiles WHERE id = ?`, p.ID).Scan(&sortOrder, &oldPassword)
	if errors.Is(err, sql.ErrNoRows) {
		sortOrder = s.nextHostOrder(p.FolderID)
	} else if err != nil {
		return err
	}

	// A new password goes to the keychain only; failure fails the save.
	dbPassword := oldPassword
	switch {
	case p.Password != "":
		dbPassword = ""
		if err := s.storeSecret(rdpSecretKey(p.ID), p.Password); err != nil {
			return err
		}
	case p.ClearPassword:
		dbPassword = ""
		if s.secrets != nil {
			_ = s.secrets.Delete(rdpSecretKey(p.ID))
		}
	}

	if p.Options.DrivePaths == nil {
		p.Options.DrivePaths = []string{}
	}
	opts, err := json.Marshal(p.Options)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO rdp_profiles (`+rdpColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name=excluded.name, host=excluded.host, port=excluded.port, username=excluded.username,
    domain=excluded.domain, password=excluded.password, width=excluded.width, height=excluded.height,
    fullscreen=excluded.fullscreen, folder_id=excluded.folder_id, options=excluded.options
`, p.ID, p.Name, p.Host, p.Port, p.Username, p.Domain, dbPassword, p.Width, p.Height, fullscreen, p.FolderID, sortOrder, string(opts))
	return err
}

func (s *Store) DeleteRDPProfile(id string) error {
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	if s.secrets != nil {
		_ = s.secrets.Delete(rdpSecretKey(id))
	}
	s.deleteMeta(KindRDP, id)
	_, err := s.db.Exec(`DELETE FROM rdp_profiles WHERE id = ?`, id)
	return err
}

// GetRDPProfile returns the profile with its real password for the built-in
// client and encrypted export.
func (s *Store) GetRDPProfile(id string) (rdp.RDPProfile, error) {
	return s.getRDPProfile(id, true)
}

// GetRDPLaunchProfile reads the system client's configuration without resolving
// the app's saved password.
func (s *Store) GetRDPLaunchProfile(id string) (rdp.RDPProfile, error) {
	return s.getRDPProfile(id, false)
}

func (s *Store) getRDPProfile(id string, revealPassword bool) (rdp.RDPProfile, error) {
	p, err := scanRDP(s.db.QueryRow(`SELECT `+rdpColumns+` FROM rdp_profiles WHERE id = ?`, id))
	if err != nil {
		return p, fmt.Errorf("get rdp profile: %w", err)
	}
	if revealPassword {
		s.fillRDPPassword(&p, true)
	} else {
		p.Password = ""
	}
	return p, nil
}
