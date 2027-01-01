package standalone

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

const backupLimit = 48 << 20

var backupMagic = []byte("CADDY-SINGLE-BACKUP-1\n")

type portable struct {
	State       state             `json:"state"`
	Credentials map[string]string `json:"credentials"`
}

func backupKey(password string, salt []byte) ([]byte, error) {
	if len(password) < 12 || len(password) > 128 {
		return nil, errors.New("备份密码请使用 12–128 个字节，并单独保存")
	}
	return scrypt.Key([]byte(password), salt, 32768, 8, 1, 32)
}

func encryptBackup(raw []byte, password string) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := backupKey(password, salt)
	if err != nil {
		return nil, err
	}
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append(append(append([]byte{}, backupMagic...), salt...), nonce...)
	return aead.Seal(out, nonce, raw, backupMagic), nil
}

func decryptBackup(raw []byte, password string) ([]byte, error) {
	if len(raw) > backupLimit || len(raw) < len(backupMagic)+16+12+16 || !bytes.HasPrefix(raw, backupMagic) {
		return nil, errors.New("这不是有效的单机版备份文件")
	}
	offset := len(backupMagic)
	key, err := backupKey(password, raw[offset:offset+16])
	if err != nil {
		return nil, err
	}
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	offset += 16
	plain, err := aead.Open(nil, raw[offset:offset+12], raw[offset+12:], backupMagic)
	if err != nil {
		return nil, errors.New("备份密码不正确，或文件已损坏")
	}
	return plain, nil
}

func (s *Server) exportBackup(password string) ([]byte, error) {
	return s.packBackup(password, copyState(s.store.state))
}

// Pack a private snapshot outside the session lock. The caller holds the
// configuration lock so a concurrent restore cannot retire this certificate tree.
func (s *Server) packBackup(password string, snapshot state) ([]byte, error) {
	export := portable{State: snapshot, Credentials: map[string]string{}}
	for i := range export.State.Sites {
		export.State.Sites[i].RetryAt, export.State.Sites[i].RetryCount = 0, 0
	}
	export.State.SetupHash = ""
	export.State.Password = ""
	export.State.AdminHTTPS = adminHTTPS{}
	export.State.AdminGrants = nil
	export.State.CertificateGeneration = 0
	for i, a := range export.State.Accounts {
		secret, err := s.store.open(a)
		if err != nil {
			return nil, err
		}
		export.Credentials[a.ID] = secret
		export.State.Accounts[i].Sealed = ""
	}
	raw, err := json.Marshal(export)
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	entry, err := archive.Create("state.json")
	if err != nil {
		return nil, err
	}
	if _, err = entry.Write(raw); err != nil {
		return nil, err
	}
	total := len(raw)
	root := filepath.Join(s.store.dir, snapshot.certificateDir())
	err = filepath.WalkDir(root, func(name string, d fs.DirEntry, e error) error {
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("证书目录包含符号链接，无法备份")
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if strings.HasSuffix(name, ".lock") {
			return nil
		}
		total += int(info.Size())
		if total > 32<<20 {
			return errors.New("备份数据超过 32 MiB 上限")
		}
		b, e := os.ReadFile(name)
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		relative, e := filepath.Rel(root, name)
		if e != nil {
			return e
		}
		w, e := archive.Create("certificates/" + filepath.ToSlash(relative))
		if e != nil {
			return e
		}
		_, e = w.Write(b)
		return e
	})
	if err != nil {
		return nil, err
	}
	if err = archive.Close(); err != nil {
		return nil, err
	}
	return encryptBackup(buffer.Bytes(), password)
}

func (s *Server) restoreBackup(raw []byte, password string) error {
	if s.store.state.Password == "" {
		return errors.New("请先完成首次设置并登录")
	}
	plain, err := decryptBackup(raw, password)
	if err != nil {
		return err
	}
	reader, err := zip.NewReader(bytes.NewReader(plain), int64(len(plain)))
	if err != nil {
		return errors.New("备份内容无效")
	}
	var data portable
	files := map[string][]byte{}
	total := uint64(0)
	if len(reader.File) > 10000 {
		return errors.New("备份文件数量过多")
	}
	for _, f := range reader.File {
		if f.UncompressedSize64 > (32<<20)-total || f.Mode()&os.ModeSymlink != 0 || !f.Mode().IsRegular() || path.Clean(f.Name) != f.Name || strings.Contains(f.Name, "\\") {
			return errors.New("备份包含无效或过大的文件")
		}
		total += f.UncompressedSize64
		if f.Name != "state.json" && !strings.HasPrefix(f.Name, "certificates/") {
			return errors.New("备份包含未知文件")
		}
		if strings.HasPrefix(f.Name, "/") || strings.Contains(f.Name, "../") {
			return errors.New("备份路径无效")
		}
		if _, exists := files[f.Name]; exists {
			return errors.New("备份包含重复文件")
		}
		source, e := f.Open()
		if e != nil {
			return errors.New("无法读取备份")
		}
		b, e := io.ReadAll(io.LimitReader(source, 32<<20+1))
		source.Close()
		if e != nil || len(b) > 32<<20 {
			return errors.New("无法读取备份")
		}
		files[f.Name] = b
	}
	if err = json.Unmarshal(files["state.json"], &data); err != nil || data.State.Version != 1 {
		return errors.New("备份数据版本无效")
	}
	if len(data.State.Sites) > 1000 || len(data.State.Accounts) > 50 {
		return errors.New("备份超过单机容量上限")
	}
	seen := map[string]bool{}
	for i := range data.State.Accounts {
		a := &data.State.Accounts[i]
		if a.ID == "" || seen[a.ID] || !knownProvider(a.Provider) {
			return errors.New("备份 DNS 账号无效")
		}
		seen[a.ID] = true
		secret, ok := data.Credentials[a.ID]
		if !ok || secret == "" {
			return errors.New("备份中缺少 DNS 凭据")
		}
		if _, err := decodeCredentials(a.Provider, secret); err != nil {
			return errors.New("备份 DNS 凭据格式无效")
		}
		a.Sealed = s.store.seal(a.ID, secret)
	}
	domains := map[string]bool{}
	for i := range data.State.Sites {
		site := &data.State.Sites[i]
		domain, e := normalizeDomain(site.Domain)
		if e != nil || domains[domain] || !seen[site.AccountID] {
			return errors.New("备份站点配置无效")
		}
		domains[domain] = true
		site.Domain = domain
		site.RetryAt, site.RetryCount = 0, 0
		site.Managed = nil // Never delete DNS from the old machine before an explicit resync.
		if err := site.normalize(); err != nil {
			return err
		}
		if domain == s.adminDomain() {
			return errors.New("备份站点与当前后台域名冲突")
		}
		if _, e = hostedZone([]Zone{site.Zone}, site.Zone.ID, domain); e != nil {
			return e
		}
		site.DNSStatus = "pending"
		site.Message = "已恢复，请核对本机 IP 后同步解析"
		site.SyncedAt = ""
	}
	if err := validateReferences(data.State); err != nil {
		return err
	}
	data.State.Password = s.store.state.Password
	data.State.AdminHTTPS = s.store.state.AdminHTTPS
	data.State.AdminGrants = s.store.state.AdminGrants
	data.State.CertificateGeneration = time.Now().UnixNano()
	data.State.SetupHash = ""
	data.State.Settings = s.store.state.Settings // Keep the destination address, never the backup source.
	root := filepath.Join(s.store.dir, s.store.state.certificateDir())
	staged := filepath.Join(s.store.dir, data.State.certificateDir())
	if err = os.Mkdir(staged, 0700); err != nil {
		return errors.New("无法准备证书目录，请检查磁盘空间和权限")
	}
	defer func() {
		if s.store.state.CertificateGeneration != data.State.CertificateGeneration {
			_ = os.RemoveAll(staged)
		}
	}()
	for name, b := range files {
		if name == "state.json" {
			continue
		}
		name = filepath.Join(staged, filepath.FromSlash(strings.TrimPrefix(name, "certificates/")))
		if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(name, b, 0600); err != nil {
			return err
		}
	}
	if err = s.commit(data.State); err != nil {
		return err
	}
	if err = os.RemoveAll(root); err != nil {
		s.logs.service.add(logEntry{Level: "warn", Logger: "restore", Message: "恢复已完成，旧证书目录未能清理"})
	}
	return nil
}

func (s *Server) backupAPI(w http.ResponseWriter, r *http.Request) {
	var input struct {
		credentials
		Password string `json:"password"`
	}
	if err := decode(w, r, &input); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if !s.reauth(w, r, input.credentials) {
		return
	}
	snapshot := copyState(s.store.state)
	raw, err := outside(s, func() ([]byte, error) { return s.packBackup(input.Password, snapshot) })
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"gateway-backup-%s.gwb\"", time.Now().Format("20060102-150405")))
	w.WriteHeader(200)
	s.mu.Unlock()
	defer s.mu.Lock()
	_, _ = w.Write(raw)
}

func (s *Server) restoreAPI(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, backupLimit+2<<20)
	if _, err := outside(s, func() (struct{}, error) { return struct{}{}, r.ParseMultipartForm(1 << 20) }); err != nil {
		writeError(w, 400, "备份文件过大或上传失败")
		return
	}
	defer r.MultipartForm.RemoveAll()
	if _, ok := s.current(r); !ok {
		writeError(w, 401, "请重新登录")
		return
	}
	if r.PostFormValue("confirm") != "replace" {
		writeError(w, 400, "请确认替换当前站点、DNS 账号和证书")
		return
	}
	if !s.reauth(w, r, credentials{r.PostFormValue("current_password"), r.PostFormValue("otp")}) {
		return
	}
	file, _, err := r.FormFile("backup")
	if err != nil {
		writeError(w, 400, "请选择备份文件")
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, backupLimit+1))
	if err != nil || len(raw) > backupLimit {
		writeError(w, 400, "备份文件过大")
		return
	}
	if err = s.restoreBackup(raw, r.PostFormValue("backup_password")); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.logs.service.add(logEntry{Level: "info", Logger: "restore", Message: "已恢复站点、DNS 账号和证书，等待同步解析"})
	clear(s.sessions)
	v := s.newSession(w, r)
	writeJSON(w, 200, map[string]string{"csrf": v.CSRF, "message": "站点和 DNS 账号已恢复，请核对本机 IP 后同步站点解析"})
}
