package gateway

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

//go:embed offline.js
var offlineScript string

func (h *Handler) offlineWorker(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeText(w, 405, "method not allowed")
		return
	}
	allowed, err := h.app.allowed(r.Context(), r.Host)
	if err != nil {
		writeText(w, 503, "entry unavailable")
		return
	}
	if !allowed {
		writeText(w, 404, "entry not found")
		return
	}
	options, _ := json.Marshal(h.app.probeOptions())
	page := h.app.renderRedirectPage("[]", string(options))
	hash := sha256.Sum256([]byte(page + offlineScript))
	name, _ := json.Marshal(fmt.Sprintf("gateway-entry-%x", hash[:8]))
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Service-Worker-Allowed", "/")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, strings.Replace(offlineScript, "/*GATEWAY_CACHE*/\"gateway-entry\"", string(name), 1))
	}
}
