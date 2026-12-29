package main

import (
	"net/http"
	"net/url"
	"strings"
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

// L'export JSON garde le total du ticket dont une dépense vient.
func TestExportKeepsTicketTotal(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	b := Bill{ProjectID: "maison", What: "Part du ticket", Amount: 5, TicketTotal: 42.5, Timestamp: 1_800_000_000, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	if rec := alice.upload(alice.do("GET", "/p/maison/export.json", nil).Body.Bytes()); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	if got := allBills(t, srv, "maison-2"); len(got) != 1 || got[0].TicketTotal != 42.5 {
		t.Errorf("total du ticket après import : %+v", got)
	}
}

// MoneyBuster ne limite pas le libellé : l'export d'un tel projet doit revenir.
func TestExportKeepsLongLabel(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	what := strings.Repeat("a", 1000)
	b := Bill{ProjectID: "maison", What: what, Amount: 5, Timestamp: 1_800_000_000, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	if rec := alice.upload(alice.do("GET", "/p/maison/export.json", nil).Body.Bytes()); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	if got := allBills(t, srv, "maison-2"); len(got) != 1 || got[0].What != what {
		t.Errorf("libellé après import : %d dépenses", len(got))
	}
}

// Une dépense négative ou plus fine que le centime (import, MoneyBuster) se modifie sans toucher à son montant.
func TestEditKeepsUntouchedAmount(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a := itoa(ms[0].ID)
	for _, amount := range []float64{-20, 0, 33.3333} {
		b := Bill{ProjectID: "maison", What: "Avoir", Amount: amount, Timestamp: at("2026-01-31"), PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
		path := "/p/maison/d/" + itoa(b.ID)
		wants(t, alice.page(path), `value="`+typed(amount)+`"`)
		form := url.Values{"amount": {typed(amount)}, "what": {"Avoir du magasin"}, "payer": {a}, "for": {a}, "date": {"2026-01-31"}}
		alice.post(path, form)
		if got, _ := srv.st.Bill("maison", b.ID); got.Amount != amount || got.What != "Avoir du magasin" {
			t.Errorf("%v : devenu %v, « %s »", amount, got.Amount, got.What)
		}
		form.Set("amount", "-5")
		if rec := alice.do("POST", path, form); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v changé en -5 : %d", amount, rec.Code)
		}
	}
}
