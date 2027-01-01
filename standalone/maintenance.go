package standalone

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/ai-ops-om/leap/gateway"
)

// One patch per slot. Reordering/deleting sites always writes a fresh v1 base
// and drops all patches in the same transaction. Fold them on orderly close
// so a rollback to the previous binary reads the latest configuration.
var sitePatches = []byte("site_updates")

func (st *localStore) readPatches() error {
	return st.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(sitePatches)
		if b == nil {
			return nil
		}
		st.patched = true
		return b.ForEach(func(k, v []byte) error {
			var site Site
			if len(k) != 8 || json.Unmarshal(v, &site) != nil || site.ID == "" {
				return errors.New("无法读取站点增量记录")
			}
			i := binary.BigEndian.Uint64(k)
			if i == uint64(len(st.state.Sites)) {
				st.state.Sites = append(st.state.Sites, site)
			} else if i < uint64(len(st.state.Sites)) && st.state.Sites[i].ID == site.ID {
				st.state.Sites[i] = site
			} else {
				return errors.New("站点增量与原始数据不一致")
			}
			return nil
		})
	})
}

func (st *localStore) checkpoint() error {
	if st.patched {
		return st.save(st.state)
	}
	return nil
}

func (s *Server) commitSite(next state, i int) error {
	st := s.store
	old := st.state
	raw, err := json.Marshal(next.Sites[i])
	if err != nil {
		return err
	}
	err = st.db.Update(func(tx *bolt.Tx) error {
		b, e := tx.CreateBucketIfNotExists(sitePatches)
		if e != nil {
			return e
		}
		if i < len(old.Sites) {
			if err := st.rememberSite(tx, old.Sites[i], next.Sites[i]); err != nil {
				return err
			}
		}
		return b.Put(binary.BigEndian.AppendUint64(nil, uint64(i)), raw)
	})
	if err != nil {
		return errors.New("站点未保存，请检查磁盘空间")
	}
	st.state = next
	st.patched = true
	st.revision++
	if s.gatewayApp != nil {
		v := next.Sites[i]
		var target *gateway.LocalSite
		if v.Enabled && v.DNSStatus == "ready" {
			target = &gateway.LocalSite{Targets: v.destinations(), FallbackURLs: v.Fallback.URLs, FallbackSource: v.Fallback.Source}
		}
		err = s.gatewayApp.UpdateLocalSite(v.Domain, target)
	} else {
		err = s.apply(next)
	}
	if err != nil {
		if e := st.save(old); e != nil {
			return errors.New("网关更新失败且无法恢复站点数据")
		}
		return errors.New("网关更新失败，已恢复原配置")
	}
	if i >= len(old.Sites) || !sameProbeSite(old.Sites[i], next.Sites[i]) {
		s.refreshChecks(old, next)
	}
	return nil
}

// Check in a read transaction, never while holding the console mutex.
func (s *Server) monitorDatabase() {
	s.jobs.wg.Go(func() {
		tick := time.NewTicker(24 * time.Hour)
		defer tick.Stop()
		for {
			select {
			case <-s.jobs.ctx.Done():
				return
			case <-tick.C:
				if err := checkDB(s.store.db); err != nil {
					s.logs.service.add(logEntry{Level: "error", Logger: "storage", Message: "数据库完整性检查失败，请检查磁盘和备份"})
				}
			}
		}
	})
}

func checkDB(db *bolt.DB) error {
	return db.View(func(tx *bolt.Tx) error {
		var first error
		for err := range tx.Check() {
			if first == nil {
				first = err
			}
		}
		return first
	})
}

// Keep one atomic, local database snapshot, never copy the master key into
// the snapshot. An update from an older worker is covered on first startup.
func (st *localStore) snapshot() error {
	if err := st.checkpoint(); err != nil {
		return err
	}
	return atomicDBFile(st.dir, "gateway.pre-upgrade.db", func(dest string) error {
		return st.db.View(func(tx *bolt.Tx) error { return tx.CopyFile(dest, 0600) })
	})
}

func atomicDBFile(dir, name string, write func(string) error) error {
	tmp, err := os.MkdirTemp(dir, ".leap-db-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, name)
	if err = write(file); err != nil {
		return err
	}
	check, err := bolt.Open(file, 0600, &bolt.Options{ReadOnly: true})
	if err != nil {
		return err
	}
	if err = errors.Join(checkDB(check), check.Close()); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(file, filepath.Join(dir, name))
}

func (st *localStore) onVersion(version string) error {
	if !releaseTag.MatchString(version) {
		return nil
	}
	var previous string
	if err := st.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte("gateway")); b != nil {
			previous = string(b.Get([]byte("version")))
		}
		return nil
	}); err != nil {
		return err
	}
	if previous == version {
		return nil
	}
	if st.state.Password != "" {
		if err := st.snapshot(); err != nil {
			return fmt.Errorf("升级前数据库快照失败：%w", err)
		}
	}
	return st.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("gateway"))
		if err != nil {
			return err
		}
		return b.Put([]byte("version"), []byte(version))
	})
}

// CompactDatabase requires an offline database. Never modify the live file
// before validating the replacement and syncing it on the same filesystem.
func CompactDatabase(dir string) error {
	name := filepath.Join(dir, "gateway.db")
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("请选择普通数据库文件")
	}
	db, err := bolt.Open(name, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return err
	}
	defer db.Close()
	if err = checkDB(db); err != nil {
		return err
	}
	return atomicDBFile(dir, "gateway.db", func(path string) error {
		dest, err := bolt.Open(path, 0600, nil)
		if err != nil {
			return err
		}
		if err = errors.Join(bolt.Compact(dest, db, 32<<20), dest.Close()); err != nil {
			return err
		}
		// root may compact an installation owned by a dynamic systemd user.
		if owner, ok := info.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
			return os.Chown(path, int(owner.Uid), int(owner.Gid))
		}
		return nil
	})
}
