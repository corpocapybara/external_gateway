package uonet

import (
	"net/http"
	"net/url"
	"strings"
)

// childCookies are the per-child cookies the student module reads. The jar
// never keeps them (a server-set value would pick a child behind our back);
// a student data call adds them per request from the chosen child.
var childCookies = []string{
	"idBiezacyUczen",
	"idBiezacyDziennik",
	"idBiezacyDziennikPrzedszkole",
	"idBiezacyDziennikWychowankowie",
	"biezacyRokSzkolny",
}

// childCookieJar wraps a jar and drops the child cookies on SetCookies.
type childCookieJar struct {
	http.CookieJar
}

func (j childCookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	kept := make([]*http.Cookie, 0, len(cookies))
	for _, c := range cookies {
		drop := false
		for _, n := range childCookies {
			if strings.EqualFold(c.Name, n) {
				drop = true
				break
			}
		}
		if !drop {
			kept = append(kept, c)
		}
	}
	j.CookieJar.SetCookies(u, kept)
}
