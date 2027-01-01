package standalone

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Keep only user-editable site configuration. Credentials, record IDs and
// sync results always belong to the live site and cannot be rolled back.
type siteVersion struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Targets  []string  `json:"targets"`
	Fallback Fallback  `json:"fallback"`
	Enabled  bool      `json:"enabled"`
	GroupID  string    `json:"group_id"`
}

const historyLimit = 20

var historyBucket = []byte("site_history_v1")

func configOf(v Site) siteVersion {
	return siteVersion{Targets: v.destinations(), Fallback: v.Fallback, Enabled: v.Enabled, GroupID: v.GroupID}
}
func configRevision(site Site) string {
	raw, _ := json.Marshal(configOf(site))
	return digest(string(raw))
}

func (st *localStore) versions(tx *bolt.Tx, site Site) ([]siteVersion, error) {
	b := tx.Bucket(historyBucket)
	if b == nil {
		return nil, nil
	}
	raw := b.Get([]byte(site.ID))
	if raw == nil {
		return nil, nil
	}
	text, err := st.open(Account{ID: "history/" + site.ID + "/" + site.Domain, Sealed: string(raw)})
	var rows []siteVersion
	if err != nil || json.Unmarshal([]byte(text), &rows) != nil {
		return nil, errors.New("无法读取站点历史版本")
	}
	return rows, nil
}

func (st *localStore) rememberSite(tx *bolt.Tx, old, next Site) error {
	if old.ID != next.ID || old.Domain != next.Domain || old.ID == "" {
		return nil
	}
	if old.GroupID == next.GroupID && old.Enabled == next.Enabled && old.Fallback.Source == next.Fallback.Source && slices.Equal(old.Fallback.URLs, next.Fallback.URLs) && slices.Equal(old.destinations(), next.destinations()) {
		return nil
	}
	rows, err := st.versions(tx, old)
	if err != nil {
		return err
	}
	prev := configOf(old)
	prev.At = time.Now().UTC()
	prev.ID = randomID(12)
	rows = append([]siteVersion{prev}, rows[:min(len(rows), historyLimit-1)]...)
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	b, err := tx.CreateBucketIfNotExists(historyBucket)
	if err != nil {
		return err
	}
	return b.Put([]byte(old.ID), []byte(st.seal("history/"+old.ID+"/"+old.Domain, string(raw))))
}
func (st *localStore) recordChanges(tx *bolt.Tx, next state) error {
	b := tx.Bucket(historyBucket)
	if st.state.CertificateGeneration != next.CertificateGeneration {
		if b != nil {
			return tx.DeleteBucket(historyBucket)
		}
		return nil
	}
	byID := make(map[string]Site, len(next.Sites))
	for _, site := range next.Sites {
		byID[site.ID] = site
	}
	for _, old := range st.state.Sites {
		if v, ok := byID[old.ID]; ok && v.Domain == old.Domain {
			if err := st.rememberSite(tx, old, v); err != nil {
				return err
			}
		} else if b != nil {
			if err := b.Delete([]byte(old.ID)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) historyAPI(w http.ResponseWriter, r *http.Request, site Site) {
	var rows []siteVersion
	err := s.store.db.View(func(tx *bolt.Tx) error {
		var err error
		rows, err = s.store.versions(tx, site)
		return err
	})
	if err != nil {
		writeError(w, 500, "读取历史版本失败")
		return
	}
	if r.Method == "GET" {
		writeJSON(w, 200, map[string]any{"versions": rows, "current": configOf(site), "revision": configRevision(site)})
		return
	}
	var in struct {
		credentials
		ID       string `json:"id"`
		Revision string `json:"revision"`
	}
	if decode(w, r, &in) != nil {
		writeError(w, 400, "请选择历史版本")
		return
	}
	if in.Revision != configRevision(site) {
		writeError(w, 409, "当前配置已经变化，请重新打开历史记录")
		return
	}
	i := slices.IndexFunc(rows, func(v siteVersion) bool { return v.ID == in.ID })
	if i < 0 {
		writeError(w, 404, "历史版本不存在或已过期")
		return
	}
	v := rows[i]
	if !s.confirmMutation(w, r, in.credentials, "回滚站点配置 "+site.Domain) {
		return
	}
	next := s.store.state
	next.Sites = slices.Clone(next.Sites)
	idx := slices.IndexFunc(next.Sites, func(v Site) bool { return v.ID == site.ID })
	site.Targets, site.Fallback, site.GroupID, site.Enabled = v.Targets, v.Fallback, v.GroupID, v.Enabled
	site.RetryAt, site.RetryCount = 0, 0
	if err := site.normalize(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if !site.Enabled {
		site.Message = "站点已停用，原 DNS 解析保留"
	} else if site.DNSStatus == "ready" {
		site.Message = "已恢复站点配置，现有解析保留"
	} else {
		site.Message = "已恢复站点配置，请核对并同步解析"
	}
	next.Sites[idx] = site
	if err := validateReferences(next); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if err := s.commitSite(next, idx); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, site)
}
