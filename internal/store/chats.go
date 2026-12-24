package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// A remote row is only a bookmark. Never put a title, prompt or tool
// output in the index, including for local chats.
type Chat struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Mode     string `json:"mode"`
	Updated  int64  `json:"updated"`
}

type ChatMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func (s *Store) Chats(host string) ([]Chat, error) {
	rows, err := s.db.Query(`SELECT id,provider,CASE WHEN remote_id='' THEN 'local' ELSE 'remote' END,updated
		FROM agent_chats WHERE host_id=? ORDER BY updated DESC`, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Chat{}
	for rows.Next() {
		var c Chat
		if err := rows.Scan(&c.ID, &c.Provider, &c.Mode, &c.Updated); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) ChatReference(host, id string) (provider, remoteID string, err error) {
	err = s.db.QueryRow("SELECT provider,remote_id FROM agent_chats WHERE host_id=? AND id=?", host, id).Scan(&provider, &remoteID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return
}

func (s *Store) DeleteChat(host, id string) error {
	_, err := s.db.Exec("DELETE FROM agent_chats WHERE host_id=? AND id=?", host, id)
	return err
}

// Each database uses a separate keychain entry. A missing key for an
// existing database must never be silently replaced.
func (s *Store) chatCipher(create bool) (cipher.AEAD, error) {
	s.chatKeyMu.Lock()
	defer s.chatKeyMu.Unlock()
	if s.secrets == nil {
		return nil, ErrNoSecureStorage
	}
	id, err := s.GetSetting("chat.key_id")
	if err != nil {
		return nil, err
	}
	if id == "" && create {
		candidate := rand.Text()
		key := make([]byte, 32)
		defer clear(key)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		if err = s.secrets.Set("chat:"+candidate, base64.StdEncoding.EncodeToString(key)); err != nil {
			return nil, err
		}
		if _, err = s.db.Exec("INSERT OR IGNORE INTO settings(key,value) VALUES ('chat.key_id',?)", candidate); err != nil {
			return nil, err
		}
		id, err = s.GetSetting("chat.key_id")
		if err != nil {
			return nil, err
		}
		if id != candidate {
			_ = s.secrets.Delete("chat:" + candidate)
		}
	}
	if id == "" {
		return nil, ErrSecretNotFound
	}
	raw, err := s.secrets.Get("chat:" + id)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	defer clear(key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid chat key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func chatAAD(host, id, provider string) []byte {
	return []byte("chat-v1\x00" + host + "\x00" + id + "\x00" + provider)
}

// SaveChat appends one encrypted exchange or updates a remote bookmark.
// Immutable identity fields prevent a new tab from rebinding a chat.
func (s *Store) SaveChat(profile, host, id, provider, remoteID string, messages []ChatMessage) error {
	var blob []byte
	if remoteID == "" {
		if len(messages) == 0 {
			return errors.New("empty local chat")
		}
		g, err := s.chatCipher(true)
		if err != nil {
			return err
		}
		plain, err := json.Marshal(messages)
		if err != nil {
			return err
		}
		defer clear(plain)
		blob = g.Seal(nil, nil, plain, chatAAD(host, id, provider))
	} else if len(messages) > 0 {
		return errors.New("remote chat must not contain local messages")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO agent_chats(id,host_id,profile_id,provider,remote_id,updated)
		SELECT ?,?,?,?,?,? WHERE ?='' OR EXISTS(SELECT 1 FROM ssh_profiles WHERE id=?)
		ON CONFLICT(id) DO UPDATE SET updated=excluded.updated WHERE host_id=excluded.host_id AND
		profile_id=excluded.profile_id AND provider=excluded.provider AND remote_id=excluded.remote_id`,
		id, host, profile, provider, remoteID, time.Now().UnixMilli(), profile, profile)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("chat or SSH profile changed")
	}
	if blob != nil {
		if _, err = tx.Exec("INSERT INTO agent_turns(chat_id,ciphertext) VALUES (?,?)", id, blob); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Bound both WebView traffic and the context replayed after reconnect.
func (s *Store) LocalMessages(host, id, provider string, budget int) ([]ChatMessage, error) {
	if budget <= 0 {
		return nil, nil
	}
	g, err := s.chatCipher(false)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT t.ciphertext FROM agent_turns t JOIN agent_chats c ON c.id=t.chat_id
		WHERE c.host_id=? AND c.id=? AND c.provider=? AND c.remote_id='' ORDER BY t.id DESC LIMIT 200`, host, id, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []ChatMessage
	for rows.Next() {
		var blob []byte
		if err = rows.Scan(&blob); err != nil {
			return nil, err
		}
		plain, err := g.Open(nil, nil, blob, chatAAD(host, id, provider))
		if err != nil {
			return nil, errors.New("cannot decrypt chat history")
		}
		var exchange []ChatMessage
		err = json.Unmarshal(plain, &exchange)
		clear(plain)
		if err != nil {
			return nil, err
		}
		for i := len(exchange) - 1; i >= 0; i-- {
			m := exchange[i]
			if len(m.Text) > budget {
				if len(messages) > 0 {
					budget = 0
					break
				}
				m.Text = m.Text[len(m.Text)-budget:]
			}
			budget -= len(m.Text)
			messages = append(messages, m)
		}
		if budget <= 0 {
			break
		}
	}
	slices.Reverse(messages)
	return messages, rows.Err()
}
