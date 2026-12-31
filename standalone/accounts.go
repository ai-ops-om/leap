package standalone

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

func (s *Server) account(id string) (Account, error) {
	for _, a := range s.store.state.Accounts {
		if a.ID == id {
			secret, err := s.store.open(a)
			a.Secret = secret
			return a, err
		}
	}
	return Account{}, errors.New("找不到此 DNS 账号")
}

func (s *Server) saveAccount(w http.ResponseWriter, r *http.Request, id string) {
	var input struct {
		credentials
		Name        string            `json:"name"`
		Provider    string            `json:"provider"`
		Token       string            `json:"token"`
		TokenID     string            `json:"token_id"`
		Credentials map[string]string `json:"credentials"`
	}
	if err := decode(w, r, &input); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 100 || !knownProvider(input.Provider) {
		writeError(w, 400, "请选择服务商并填写账号备注")
		return
	}
	if !s.confirmMutation(w, r, input.credentials, "保存 DNS 账号 "+input.Name) {
		return
	}
	if id == "" && len(s.store.state.Accounts) >= 50 {
		writeError(w, 400, "最多添加 50 个 DNS 账号")
		return
	}
	a := Account{ID: id, Name: input.Name, Provider: input.Provider}
	if id == "" {
		a.ID = randomID(12)
	} else {
		old, err := s.account(id)
		if err != nil {
			writeError(w, 404, err.Error())
			return
		}
		if old.Provider != input.Provider {
			writeError(w, 400, "修改服务商请添加新账号")
			return
		}
		a.Secret = old.Secret
	}
	if input.Token != "" || input.TokenID != "" {
		if len(input.Credentials) > 0 || (a.Provider != "cloudflare" && a.Provider != "dnspod") {
			writeError(w, 400, "凭据格式不正确")
			return
		}
		input.Credentials = map[string]string{"token": input.Token}
		if input.TokenID != "" {
			input.Credentials["token_id"] = input.TokenID
		}
	}
	if len(input.Credentials) > 0 || a.Secret == "" {
		secret, err := encodeCredentials(a.Provider, input.Credentials)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		a.Secret = secret
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	zones, err := s.dns(a).Zones(ctx)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	if len(zones) == 0 {
		writeError(w, 400, "账号已连接，但没有可管理的域名，请确认域名托管状态和密钥授权范围")
		return
	}
	auditObject(w, a.Provider+" · "+a.Name, 0)
	a.Sealed = s.store.seal(a.ID, a.Secret)
	a.Secret = ""
	next := copyState(s.store.state)
	found := false
	for i := range next.Accounts {
		if next.Accounts[i].ID == id {
			next.Accounts[i] = a
			for j := range next.Sites {
				if next.Sites[j].AccountID == id {
					next.Sites[j].RetryAt = 0
				}
			}
			found = true
		}
	}
	if !found {
		next.Accounts = append(next.Accounts, a)
	}
	if err = s.store.save(next); err != nil {
		writeError(w, 500, "账号未保存，请检查磁盘空间")
		return
	}
	a.Sealed = ""
	writeJSON(w, 200, map[string]any{"account": a, "zones": zones})
}

func (s *Server) accountAPI(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	id := parts[0]
	a, err := s.account(id)
	if err != nil {
		writeError(w, 404, err.Error())
		return
	}
	if len(parts) == 2 && parts[1] == "cleanup" && r.Method == "POST" {
		s.legacyCleanup(w, r, a)
		return
	}
	if len(parts) == 2 && parts[1] == "zones" && r.Method == "GET" {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		zones, e := s.dns(a).Zones(ctx)
		if e != nil {
			writeError(w, 502, e.Error())
			return
		}
		writeJSON(w, 200, zones)
		return
	}
	if len(parts) != 1 {
		writeError(w, 404, "找不到此操作")
		return
	}
	if r.Method == "PUT" {
		s.saveAccount(w, r, id)
		return
	}
	if r.Method == "DELETE" {
		if !s.confirmOnly(w, r, "删除 DNS 账号 "+a.Name) {
			return
		}
		for _, site := range s.store.state.Sites {
			if site.AccountID == id {
				writeError(w, 409, "此账号仍有站点使用，请先删除或更换站点账号")
				return
			}
		}
		next := copyState(s.store.state)
		next.Accounts = slices.DeleteFunc(next.Accounts, func(v Account) bool { return v.ID == id })
		if err = s.store.save(next); err != nil {
			writeError(w, 500, "账号未删除")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	writeError(w, 405, "不支持此操作")
}
