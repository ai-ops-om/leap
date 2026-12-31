package standalone

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseVersions(t *testing.T) {
	for _, tc := range []struct {
		tag, current string
		newer        bool
	}{
		{"v0.1.10", "v0.1.9", true}, {"v1.0.0", "v0.9.9", true}, {"v0.1.1", "v0.1.2", false}, {"v0.1.2", "v0.1.2", false}, {"v0.1.2-beta", "v0.1.1", false}, {"v0.1.3", "dev", false}, {"../v3.0.0", "v1.2.3", false},
	} {
		if newerRelease(tc.tag, tc.current) != tc.newer {
			t.Fatal(tc)
		}
	}
}
func TestOnlineUpdate(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	u := newUpdateManager("v0.1.2")
	s.updates = u
	calls := 0
	location := "https://invalid.example/tag/v0.1.3"
	u.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != releaseRoot+"latest" {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {location}}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})
	if w, _ := call(t, s, "GET", "/api/update?check=1", nil, nil, ""); w.Code != 401 || calls != 0 {
		t.Fatal("anonymous release lookup")
	}
	if msg := u.check(context.Background(), true); msg == "" || calls != 1 {
		t.Fatal("unexpected release origin accepted")
	}
	location = releaseRoot + "tag/v0.1.3"
	for range 2 {
		w, d := call(t, s, "GET", "/api/update?check=auto", nil, cookie, csrf)
		if w.Code != 200 || d["available"] != true || d["managed"] != false || calls != 2 {
			t.Fatalf("bad check %v", d)
		}
	}
	req := map[string]string{"version": "v0.1.3"}
	if w, _ := verifiedCall(t, s, "POST", "/api/update", req, cookie, csrf); w.Code != 409 {
		t.Fatal("unmanaged host accepted update")
	}
	u.dir = t.TempDir()
	u.statusFile = filepath.Join(t.TempDir(), "status")
	if w, _ := verifiedCall(t, s, "POST", "/api/update", req, cookie, ""); w.Code != 403 {
		t.Fatal("missing csrf")
	}
	for _, bad := range []string{"v1.0.0", "v0.1.0", "../../test", "v0.1.3;id"} {
		if w, _ := verifiedCall(t, s, "POST", "/api/update", map[string]string{"version": bad}, cookie, csrf); w.Code != 409 {
			t.Fatal("invalid update accepted")
		}
	}
	if w, _ := verifiedCall(t, s, "POST", "/api/update", req, cookie, csrf); w.Code != 202 {
		t.Fatal(w.Body.String())
	}
	if info := u.info(); info.Phase != "queued" || info.Target != "v0.1.3" {
		t.Fatal(info)
	}
	if w, _ := verifiedCall(t, s, "POST", "/api/update", req, cookie, csrf); w.Code != 409 {
		t.Fatal("duplicate request")
	}
	if err := os.WriteFile(u.statusFile, []byte("downloading v0.1.3"), 0644); err != nil {
		t.Fatal(err)
	}
	if u.info().Phase != "downloading" {
		t.Fatal("no progress")
	}
}
