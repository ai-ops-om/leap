package gateway

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

func validateRedirectHTML(page string) error {
	if page == "" {
		return nil
	}
	if len(page) > 64<<10 || !utf8.ValidString(page) || strings.ContainsRune(page, '\x00') {
		return fmt.Errorf("gateway: redirect HTML must be valid UTF-8 and at most 64 KiB")
	}
	for _, marker := range []string{"/*GATEWAY_URLS*/[]", "/*GATEWAY_OPTIONS*/{}"} {
		if strings.Count(page, marker) != 1 {
			return fmt.Errorf("gateway: redirect HTML must retain exactly one %s marker", marker)
		}
	}
	return nil
}

func (a *App) renderRedirectPage(urlsJSON, optionsJSON string) string {
	page := a.RedirectHTML
	if page == "" {
		page = redirectPage
	}
	// A single pass prevents marker-like text inside a target URL from being
	// interpreted as another substitution after JSON has already escaped it.
	return strings.NewReplacer("/*GATEWAY_URLS*/[]", urlsJSON, "/*GATEWAY_OPTIONS*/{}", optionsJSON).Replace(page)
}
