package main

import (
	"net/http"
	"net/url"
	"testing"
)

// Un montant qui s'arrondit à zéro : ni remboursement, ni avis de doublon.
func TestAmountRoundedToZero(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Pain"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}})
	n := len(allBills(t, srv, "maison"))
	if code := alice.do("POST", "/p/maison/rembourser", url.Values{"from": {z}, "to": {a}, "amount": {"0,004"}}).Code; code != http.StatusBadRequest {
		t.Errorf("remboursement de 0,004 : %d", code)
	}
	if got := len(allBills(t, srv, "maison")); got != n {
		t.Errorf("%d dépenses, attendu %d", got, n)
	}
	for amount, want := range map[string]int{"0.004": http.StatusNoContent, "10.004": http.StatusOK} {
		if code := alice.do("GET", "/p/maison/doublon?date=2026-12-10&amount="+amount, nil).Code; code != want {
			t.Errorf("avis de doublon pour %s : %d, attendu %d", amount, code, want)
		}
	}
}

// Une répétition passée à la dépense suivante depuis la lecture ne revient pas sur l'ancienne.
func TestSetRepeatAfterTheHourlyRun(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2026-12-15")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Abonnement"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}, "repeat": {"w"}})
	read := allBills(t, srv, "maison")[0]
	today = at("2026-12-18")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	read.RepeatSkip = "2026-12-17"
	if ok, err := srv.st.SetRepeat(&read, "w"); err != nil || ok {
		t.Errorf("écrit sur une répétition déjà passée : %v %v", ok, err)
	}
	repeating := 0
	for _, b := range allBills(t, srv, "maison") {
		if b.Repeat != "n" {
			repeating++
		}
	}
	if repeating != 1 {
		t.Errorf("%d dépenses se répètent, attendu 1", repeating)
	}
}
