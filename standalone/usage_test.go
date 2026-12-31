package standalone

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTrafficOverview(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 45, 0, 0, time.UTC)
	current := now.Unix() / 3600
	h := &history{Recent: []failure{{IP: "private-address"}}}
	h.Hours[5] = hour{current - 23, 3, 1}
	h.Hours[10] = hour{current, 8, 2}
	h.Hours[15] = hour{current - 24, 13, 0}
	h.Hours[16] = hour{current + 1, 21, 0}
	st := &siteStats{entries: map[string]*history{"a.test": h, "removed.test": h}}
	out := st.overview([]Site{{Domain: "a.test"}, {Domain: "empty.test"}}, now)
	series := out.Sites["a.test"]
	if len(out.Sites) != 1 || out.Start.Unix()/3600 != current-23 || series.Visits[0] != 3 || series.Reports[0] != 1 || series.Visits[23] != 8 || series.Reports[23] != 2 {
		t.Fatal("wrong traffic window", out)
	}
	for _, v := range series.Visits[1:23] {
		if v != 0 {
			t.Fatal("nonzero gap")
		}
	}
	encoded, _ := json.Marshal(out)
	if strings.Contains(string(encoded), "private-address") {
		t.Fatal("leaked report details")
	}
}
