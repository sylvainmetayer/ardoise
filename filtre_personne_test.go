package main

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestPersonFilter(t *testing.T) {
	_, alice, ms := petiteSetup(t)
	a, z, y := itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)
	add := func(what, payer string, owers ...string) {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {what}, "payer": {payer}, "for": owers, "date": {"2026-12-10"}})
	}
	add("Payée", z, a)
	add("Profitée", a, a, z)
	add("Ailleurs", y, a, y)
	body := alice.page("/p/maison?who=" + z)
	wants(t, body, "Payée", "Profitée", "2 dépenses trouvées", "20,00", `value="`+z+`" selected`)
	if strings.Contains(body, "Ailleurs") {
		t.Error("une dépense sans Zoé est listée")
	}
	wants(t, alice.page("/p/maison?who="+z+"&payer="+z), "1 dépense trouvée")
	wants(t, alice.page("/p/maison?who="+z+"&sel=1"), `name="who" value="`+z+`"`) // la modification en masse garde le filtre
}

// La confirmation d'une modification en lot garde le filtre par personne : sans lui, « toutes » débordait sur le reste du projet.
func TestBulkConfirmKeepsPersonFilter(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	for _, owers := range [][]string{{a, z}, {a}, {a}} {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Pain"}, "payer": {a}, "for": owers, "date": {"2026-12-10"}})
	}
	form := url.Values{"all": {"1"}, "who": {z}, "to-payer": {z}}
	body := alice.do("POST", "/p/maison/lot", form).Body.String()
	form = url.Values{"confirm": {"1"}}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`).FindAllStringSubmatch(body, -1) {
		form.Set(m[1], m[2])
	}
	alice.post("/p/maison/lot", form)
	changed := 0
	for _, b := range allBills(t, srv, "maison") {
		if b.PayerID == ms[1].ID {
			changed++
		}
	}
	if changed != 1 {
		t.Errorf("%d dépenses changées ; attendu 1. Formulaire : %v", changed, form)
	}
}
