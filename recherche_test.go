package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestSearchLikeTheApp(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, z, y := itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)
	cats, _ := srv.st.Labels("maison", "categories", "a")
	alice.post("/p/maison/ajouter", url.Values{"amount": {"12,50"}, "what": {"Cinéma"}, "payer": {a}, "for": {a, z}, "date": {"2026-12-10"}, "cat": {itoa(cats[0].ID)}})
	alice.post("/p/maison/ajouter", url.Values{"amount": {"80"}, "what": {"Plein 100%"}, "payer": {y}, "for": {y}, "date": {"2026-12-09"}})
	for q, want := range map[string]string{
		"cinema": "Cinéma", "CINÉ": "Cinéma", "12,50": "Cinéma", "12.5": "Cinéma", "zoe": "Cinéma", "alice cinema": "Cinéma", *cats[0].Name: "Cinéma",
		"yann": "Plein", "100%": "Plein", "80": "Plein", "cinema yann": "", "%": "Plein", "_": "", "'": "",
	} {
		body := alice.page("/p/maison?q=" + url.QueryEscape(q))
		for _, what := range []string{"Cinéma", "Plein"} {
			if got := strings.Contains(body, `<span class="row-what">`+what); got != (what == want) {
				t.Errorf("%q, %s : trouvé %v", q, what, got)
			}
		}
	}
	alice.page("/p/maison?q=" + strings.Repeat("a+", 5000)) // ne casse pas
}
