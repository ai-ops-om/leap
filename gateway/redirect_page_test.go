package gateway

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
)

func TestCustomRedirectPageRoundTripAndExistingRedisData(t *testing.T) {
	page := strings.Replace(redirectPage, "<body>", "<body><h1>正在为你选择线路</h1>", 1)
	encoded := base64.StdEncoding.EncodeToString([]byte(page))
	parsed, err := parseApp(caddyfile.NewTestDispenser("gateway {\nredirect_page_base64 "+encoded+"\n}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var config App
	if err := json.Unmarshal(parsed.(httpcaddyfile.App).Value, &config); err != nil || config.RedirectHTML != page {
		t.Fatalf("HTML did not survive Caddyfile adapter: %v", err)
	}
	if err := validateRedirectHTML(config.RedirectHTML); err != nil {
		t.Fatal(err)
	}
	app, redis := testApp(t)
	app.RedirectHTML = page
	redis.HSet("domain_map", "example.com", "https://target.example/")
	before := redis.Dump()
	response := serve(t, &Handler{app: app}, "GET", "/", "example.com", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "正在为你选择线路") || !strings.Contains(response.Body.String(), `const urls = []`) || strings.Contains(response.Body.String(), "target.example") {
		t.Fatalf("custom page not served: %s", response.Body.String())
	}
	if redis.Dump() != before {
		t.Fatal("page configuration modified business Redis")
	}
	app.RedirectHTML = ""
	response = serve(t, &Handler{app: app}, "GET", "/", "example.com", "")
	if strings.Contains(response.Body.String(), "正在为你选择线路") {
		t.Fatal("restoring built-in page retained customized HTML")
	}
}

func TestRedirectPageInjectionDoesNotReprocessURLContent(t *testing.T) {
	urls, _ := json.Marshal([]string{"https://target.example/?marker=/*GATEWAY_OPTIONS*/{}&x=</script>"})
	app := &App{}
	body := app.renderRedirectPage(string(urls), `{"timeout":5000}`)
	if !strings.Contains(body, "const urls = "+string(urls)+";") || !strings.Contains(body, `const options = {"timeout":5000};`) || strings.Contains(body, "&x=</script>") {
		t.Fatal("URL content altered injected JSON or broke script boundaries")
	}
}

func TestRedirectPageRejectsBrokenMarkersAndOversizedContent(t *testing.T) {
	for _, page := range []string{"<html>missing script</html>", redirectPage + "/*GATEWAY_URLS*/[]", strings.Repeat("x", 64<<10) + redirectPage, "\x00" + redirectPage} {
		if validateRedirectHTML(page) == nil {
			t.Fatal("invalid redirect page accepted")
		}
	}
}

func TestRedirectPagesDiscourageIndexingIncludingCachedAndCustomPages(t *testing.T) {
	for _, custom := range []bool{false, true} {
		t.Run(fmt.Sprint("custom=", custom), func(t *testing.T) {
			app, redis := testApp(t)
			app.pages = newMappingCache(2, time.Minute, 0)
			if custom {
				app.RedirectHTML = strings.Replace(redirectPage, "<title>网站入口</title>", "<title>自定义入口</title>", 1)
			}
			redis.HSet("domain_map", "example.com", "https://target.example/")
			for i := 0; i < 2; i++ {
				response := serve(t, &Handler{app: app}, "GET", "/", "example.com", "")
				if response.Code != 200 || response.Header().Get("X-Robots-Tag") != "noindex, nofollow" {
					t.Fatalf("render %d: status=%d headers=%v", i, response.Code, response.Header())
				}
			}
		})
	}
}
