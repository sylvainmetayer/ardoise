package main

import (
	"net/url"
	"strings"
	"testing"
)

// Le bouton « Partager le bilan » porte le texte de l'appli, échappé, et son script vient de static/.
func TestShareBalances(t *testing.T) {
	_, alice, ms := petiteSetup(t)
	alice.post("/p/maison/membres", url.Values{"id": {"0"}, "name": {`Ève"<i>`}, "weight": {"1"}, "activated": {"1"}})
	both := []string{itoa(ms[0].ID), itoa(ms[1].ID)}
	alice.post("/p/maison/ajouter", url.Values{"amount": {"12"}, "what": {"Pain"}, "payer": {both[0]}, "for": both, "date": {"2026-12-10"}})

	rec := alice.do("GET", "/p/maison/soldes", nil)
	body := rec.Body.String()
	wants(t, body, "Partager le bilan", `data-needs-js hidden`, `src="/static/partage.js?v=`, `id="share-status" role="status"`,
		"Maison\n", "Zoé : "+signed(-6), "alice : "+signed(6), "\n\nPour équilibrer\nZoé doit "+money(6)+" à alice")
	if strings.Contains(body, "<i>") || strings.Contains(body, `Ève"`) {
		t.Error("le nom d'une personne n'est pas échappé dans le bouton")
	}
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "unsafe-inline") {
		t.Error("la page des soldes demande des scripts en ligne")
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "<script") && !strings.Contains(line, "src=") {
			t.Errorf("script en ligne : %s", line)
		}
	}
	if js := alice.do("GET", "/static/partage.js", nil); js.Code != 200 {
		t.Errorf("partage.js : %d", js.Code)
	}
	if sw := alice.page("/sw.js"); !strings.Contains(sw, `"/static/partage.js?v=`) {
		t.Error("partage.js n'est pas dans la liste du service worker")
	}
	en := alice.do("GET", "/p/maison/soldes", nil, "Accept-Language", "en").Body.String()
	wants(t, en, "Share the balances", "\n\nTo settle up\nZoé owes "+money(6)+" to alice", "Zoé: "+signed(-6))
}
