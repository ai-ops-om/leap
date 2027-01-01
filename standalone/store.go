// Package standalone provides the local, single-owner gateway runtime.
package standalone

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

type Settings struct {
	IPv4 string `json:"ipv4"`
	IPv6 string `json:"ipv6"`
}

type Account struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Secret   string `json:"-"`
	Sealed   string `json:"sealed,omitempty"`
}

type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Site struct {
	Managed   []dnsBinding `json:"managed,omitempty"`
	ID        string       `json:"id"`
	Domain    string       `json:"domain"`
	Target    string       `json:"target,omitempty"` // Read old single-URL databases and backups.
	Targets   []string     `json:"targets"`
	Fallback  Fallback     `json:"fallback"`
	GroupID   string       `json:"group_id,omitempty"`
	AccountID string       `json:"account_id"`
	Zone      Zone         `json:"zone"`
	Enabled   bool         `json:"enabled"`

	RetryAt    int64  `json:"retry_at,omitempty"`
	RetryCount int    `json:"retry_count,omitempty"`
	DNSStatus  string `json:"dns_status"`
	Message    string `json:"message"`
	SyncedAt   string `json:"synced_at,omitempty"`
	CreatedAt  string `json:"created_at"`
}

type state struct {
	AdminGrants           map[string]int64 `json:"admin_grants,omitempty"`
	AdminHTTPS            adminHTTPS       `json:"admin_https,omitzero"`
	CertificateGeneration int64            `json:"certificate_generation,omitempty"`
	Version               int              `json:"version"`
	Password              string           `json:"password"`
	SetupHash             string           `json:"setup_hash,omitempty"`
	Settings              Settings         `json:"settings"`
	Accounts              []Account        `json:"accounts"`
	Sites                 []Site           `json:"sites"`
	Groups                []Group          `json:"groups"`
}

type localStore struct {
	db       *bolt.DB
	aead     cipher.AEAD
	state    state
	dir      string
	patched  bool
	revision uint64
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func openStore(dir string) (*localStore, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	// Taking the database lock before key initialization prevents concurrent first starts.
	db, err := bolt.Open(filepath.Join(dir, "gateway.db"), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("数据目录正在使用或无法打开：%w", err)
	}
	fail := func(e error) (*localStore, error) { db.Close(); return nil, e }
	var stored []byte
	if err = db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte("gateway")); b != nil {
			stored = append([]byte(nil), b.Get([]byte("state"))...)
		}
		return nil
	}); err != nil {
		return fail(err)
	}
	keyPath := filepath.Join(dir, "master.key")
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) && len(stored) == 0 {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return fail(err)
		}
		err = os.WriteFile(keyPath, key, 0600)
	}
	if err != nil {
		return fail(fmt.Errorf("无法读取凭据密钥（请同时恢复 master.key 和 gateway.db）：%w", err))
	}
	if len(key) != 32 {
		return fail(errors.New("凭据密钥格式无效"))
	}
	if err = os.Chmod(keyPath, 0600); err != nil {
		return fail(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fail(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return fail(err)
	}
	s := &localStore{db: db, aead: aead, dir: dir, state: state{Version: 1, Accounts: []Account{}, Sites: []Site{}}}
	if len(stored) > 0 {
		if err = json.Unmarshal(stored, &s.state); err != nil {
			return fail(err)
		}
		if s.state.Version != 1 {
			return fail(errors.New("不支持的数据版本"))
		}
	}
	if err = s.readPatches(); err != nil {
		return fail(err)
	}
	for i := range s.state.Sites {
		site := &s.state.Sites[i]
		site.Targets = site.destinations()
		site.Target = ""
	}
	return s, nil
}

func (s *localStore) save(next state) error {
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = s.db.Update(func(tx *bolt.Tx) error {
		bucket, e := tx.CreateBucketIfNotExists([]byte("gateway"))
		if e != nil {
			return e
		}
		if tx.Bucket(sitePatches) != nil {
			if err := tx.DeleteBucket(sitePatches); err != nil {
				return err
			}
		}
		if err := s.recordChanges(tx, next); err != nil {
			return err
		}
		return bucket.Put([]byte("state"), b)
	}); err == nil {
		s.revision++
		s.patched = false
		s.state = next
	}
	return err
}

func (s *localStore) seal(id, secret string) string {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return base64.RawStdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(secret), []byte(id)))
}

func (s *localStore) open(a Account) (string, error) {
	b, err := base64.RawStdEncoding.DecodeString(a.Sealed)
	if err != nil || len(b) < s.aead.NonceSize() {
		return "", errors.New("凭据无法解密，请重新填写账号")
	}
	raw, err := s.aead.Open(nil, b[:s.aead.NonceSize()], b[s.aead.NonceSize():], []byte(a.ID))
	if err != nil {
		return "", errors.New("凭据无法解密，请恢复密钥或重新填写账号")
	}
	return string(raw), nil
}

func copyState(value state) state {
	value.AdminGrants = maps.Clone(value.AdminGrants)
	value.Accounts = slices.Clone(value.Accounts)
	value.Groups = slices.Clone(value.Groups)
	value.Sites = slices.Clone(value.Sites)
	for i := range value.Sites {
		v := &value.Sites[i]
		v.Targets = slices.Clone(v.Targets)
		v.Fallback.URLs = slices.Clone(v.Fallback.URLs)
		v.Managed = slices.Clone(v.Managed)
	}
	return value
}

func hashPassword(password string) (string, error) {
	if len(password) < 12 || len(password) > 72 {
		return "", errors.New("密码请使用 12–72 个字节")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}
