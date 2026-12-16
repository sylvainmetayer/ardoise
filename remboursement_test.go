package main

import (
	"net/url"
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
