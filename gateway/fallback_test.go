package gateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFallbackTargetsOnlyAppearAfterOrdinaryBatches(t *testing.T) {
	app, redis := testApp(t)
	app.EntryDifficulty = 12
	app.EntryBatchSize = 1
	redis.HSet("domain_map", "example.com", `["https://first.example/","https://second.example/"]`)
	redis.HSet("domain_map", "other.example", `["https://imported.example/"]`)
	redis.HSet("domain_map_fallbacks", "example.com", `{"urls":["https://fallback.example/"],"source":"other.example"}`)
	redis.HSet("domain_map_fallbacks", "other.example", `{"urls":["https://recursive-must-not-appear.example/"]}`)
	cursor := ""
	want := []string{"https://first.example/", "https://second.example/", "https://fallback.example/", "https://other.example"}
	for i, target := range want {
		challenge := challengeFor(t, app, cursor)
		response := entryCall(t, app, "/_gateway/targets", map[string]any{"token": challenge.Token, "solution": solveWork(t, challenge)})
		var batch struct {
			URLs     []string `json:"urls"`
			Next     string   `json:"next"`
			Fallback bool     `json:"fallback"`
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &batch) != nil || len(batch.URLs) != 1 || batch.URLs[0] != target || batch.Fallback != (i >= 2) {
			t.Fatalf("wrong target stage %d: %s", i, response.Body.String())
		}
		cursor = batch.Next
	}
	if cursor != "" {
		t.Fatal("fallback chain did not stop")
	}
	if strings.Contains(serve(t, &Handler{app: app}, "GET", "/", "example.com", "").Body.String(), "fallback.example") {
		t.Fatal("entry HTML leaked fallback targets")
	}
}
