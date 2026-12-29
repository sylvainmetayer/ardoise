package main

import (
	"net/url"
	"regexp"
	"testing"
)

// Une partie seulement est rendue : la dépense de remboursement porte ce montant, et le reste est encore proposé.
func TestPartialReimbursement(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, b := itoa(ms[0].ID), itoa(ms[1].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"240"}, "what": {"Courses"}, "payer": {a}, "for": {a, b}, "date": {"2026-12-10"}})
	wants(t, alice.page("/p/maison/soldes"), "Autre montant", `name="amount" inputmode="decimal"`, "120,00")
	alice.post("/p/maison/rembourser", url.Values{"from": {b}, "to": {a}, "amount": {"50,5"}})
	wants(t, alice.page("/p/maison/soldes"), "69,50")
	for _, bad := range []string{"", "0", "-5", "abc"} {
		if code := alice.do("POST", "/p/maison/rembourser", url.Values{"from": {b}, "to": {a}, "amount": {bad}}).Code; code != 400 {
			t.Errorf("montant %q : %d", bad, code)
		}
	}
	if n := len(allBills(t, srv, "maison")); n != 2 {
		t.Errorf("%d dépenses, attendu 2", n)
	}
}

// Un double appui, une page rechargée ou une réponse perdue renvoient le même bouton : un seul remboursement. La page relue
// en permet un autre, même d'un montant égal.
func TestReimbursementOnce(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, b := itoa(ms[0].ID), itoa(ms[1].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"240"}, "what": {"Courses"}, "payer": {a}, "for": {a, b}, "date": {"2026-12-10"}})
	button := func() url.Values {
		m := regexp.MustCompile(`name="idem" value="([^"]+)"`).FindStringSubmatch(alice.page("/p/maison/soldes"))
		if m == nil {
			t.Fatal("le bouton ne porte pas d'identifiant")
		}
		return url.Values{"idem": {m[1]}, "from": {b}, "to": {a}, "amount": {"50"}}
	}
	first := button()
	for range 3 {
		alice.post("/p/maison/rembourser", first)
	}
	if n := len(allBills(t, srv, "maison")); n != 2 {
		t.Errorf("même bouton trois fois : %d dépenses, attendu 2", n)
	}
	alice.post("/p/maison/rembourser", button())
	if n := len(allBills(t, srv, "maison")); n != 3 {
		t.Errorf("page relue : %d dépenses, attendu 3", n)
	}
}
