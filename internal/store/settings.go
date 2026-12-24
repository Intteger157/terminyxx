package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// GetSetting returns the stored value for key, or "" when it was never set.
func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSetting stores value under key, replacing any previous value.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Only connections with no profile ID are quick connections. A live tab
// for a deleted profile must not recreate its settings with a late save.
func (s *Store) SetAgentSetting(profileID, hostID, value string) error {
	result, err := s.db.Exec(`INSERT INTO settings (key, value, ssh_profile_id)
		SELECT ?, ?, ? WHERE ? = '' OR EXISTS (SELECT 1 FROM ssh_profiles WHERE id = ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, ssh_profile_id=excluded.ssh_profile_id`,
		"agent."+hostID, value, profileID, profileID, profileID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("cannot save agent settings: SSH profile no longer exists")
	}
	return nil
}

func (s *Store) GetAgentSetting(profileID, hostID string) (string, error) {
	key := "agent." + hostID
	var value string
	var owner sql.NullString
	err := s.db.QueryRow(`SELECT value, ssh_profile_id FROM settings WHERE key=?`, key).Scan(&value, &owner)
	if errors.Is(err, sql.ErrNoRows) || (owner.Valid && owner.String != profileID) {
		return "", nil
	}
	if err != nil || owner.Valid || profileID == "" {
		return value, err
	}
	// Claim an older setting on the first authenticated connection. The
	// profile must still be the one that existed at the time of migration.
	if err := s.BindLegacyAgentSettings(profileID, []string{hostID}); err != nil {
		return "", err
	}
	err = s.db.QueryRow(`SELECT value FROM settings WHERE key=? AND ssh_profile_id=?`, key, profileID).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// LegacyAgentProfile returns the effective destination only when there
// may still be pre-v13 settings to identify before deleting this profile.
func (s *Store) LegacyAgentProfile(id string) (SSHProfile, error) {
	var p SSHProfile
	err := s.db.QueryRow(`SELECT p.id, p.host, p.port, COALESCE(i.username, p.username)
		FROM ssh_profiles p LEFT JOIN identities i ON i.id=p.identity_id
		WHERE p.id=? AND p.legacy_agent_settings=1
		AND EXISTS (SELECT 1 FROM settings WHERE key GLOB 'agent.*' AND ssh_profile_id IS NULL)`, id).
		Scan(&p.ID, &p.Host, &p.Port, &p.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return SSHProfile{}, nil
	}
	return p, err
}

func (s *Store) BindLegacyAgentSettings(profileID string, hostIDs []string) error {
	ids, err := json.Marshal(hostIDs)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE settings SET ssh_profile_id=? WHERE ssh_profile_id IS NULL
		AND key IN (SELECT 'agent.' || value FROM json_each(?))
		AND EXISTS (SELECT 1 FROM ssh_profiles WHERE id=? AND legacy_agent_settings=1)`,
		profileID, string(ids), profileID)
	return err
}
