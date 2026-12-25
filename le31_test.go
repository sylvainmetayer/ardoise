package main

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// Une dépense mensuelle du 31 passe par le dernier jour des mois courts et revient au 31. Un vrai 28 reste un 28.
func TestMonthlyRepeatKeepsThe31st(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2027-01-31")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Loyer"}, "payer": {a}, "for": {a}, "date": {"2027-01-31"}, "repeat": {"m"}})
	alice.post("/p/maison/ajouter", url.Values{"amount": {"5"}, "what": {"Le 28"}, "payer": {a}, "for": {a}, "date": {"2027-01-28"}, "repeat": {"m"}})
	today = at("2027-05-01")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	days := map[string][]string{}
	for _, b := range allBills(t, srv, "maison") {
		days[b.What] = append(days[b.What], time.Unix(b.Timestamp, 0).Format("01-02"))
	}
	for what, want := range map[string]string{"Loyer": "01-31 02-28 03-31 04-30", "Le 28": "01-28 02-28 03-28 04-28"} {
		got := days[what]
		slices.Sort(got)
		if strings.Join(got, " ") != want {
			t.Errorf("%s : %v, attendu %s", what, got, want)
		}
	}
	// Le 30 avril vise toujours le 31 ; changer la date à la main repart de ce jour-là.
	for _, b := range allBills(t, srv, "maison") {
		if b.What == "Loyer" && b.Repeat == "m" {
			if next, _ := nextRepeat(b); b.RepeatDay != 31 || next.Format("01-02") != "05-31" {
				t.Fatalf("jour visé : %d, prochaine %v", b.RepeatDay, next)
			}
			b.Timestamp = at("2027-04-12")
			if err := srv.st.SaveBill(&b, nil); err != nil {
				t.Fatal(err)
			}
			if got, _ := srv.st.Bill("maison", b.ID); got.RepeatDay != 0 {
				t.Errorf("jour visé gardé après un changement de date : %d", got.RepeatDay)
			}
		}
	}
}

// Seuls le mois et l'an gardent le jour visé : une dépense hebdomadaire qui change de mois n'en porte pas.
func TestWeeklyRepeatHasNoTargetDay(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2027-01-27")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Cours"}, "payer": {a}, "for": {a}, "date": {"2027-01-27"}, "repeat": {"w"}})
	today = at("2027-02-20")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	for _, b := range allBills(t, srv, "maison") {
		if b.RepeatDay != 0 {
			t.Errorf("jour visé %d sur une dépense hebdomadaire du %s", b.RepeatDay, time.Unix(b.Timestamp, 0).Format("01-02"))
		}
	}
}

// Exporter puis réimporter un projet garde le jour visé : la loyer du 31, tombé le 30 avril, repart le 31 mai.
func TestExportKeepsTheTargetDay(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	today := at("2027-01-31")
	srv.now = func() int64 { return today }
	a := itoa(ms[0].ID)
	alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {"Loyer"}, "payer": {a}, "for": {a}, "date": {"2027-01-31"}, "repeat": {"m"}})
	today = at("2027-04-30")
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if rec := alice.upload(alice.do("GET", "/p/maison/export.json", nil).Body.Bytes()); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	seen := 0
	for _, b := range allBills(t, srv, "maison-2") {
		if b.Repeat == "m" {
			seen++
			if next, _ := nextRepeat(b); next.Format("01-02") != "05-31" {
				t.Errorf("prochaine après import : %s, attendu 05-31", next.Format("01-02"))
			}
		}
	}
	if seen != 1 {
		t.Fatalf("%d dépenses répétées importées, attendu 1", seen)
	}
}
