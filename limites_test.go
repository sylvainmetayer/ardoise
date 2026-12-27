package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func midi(day string) int64 {
	d, _ := time.ParseInLocation("2006-01-02 15:04", day+" 12:00", time.Local)
	return d.Unix()
}

// Un téléphone pas encore synchronisé renvoie la répétition déjà passée à la dépense suivante : la série ne double pas.
func TestStaleEditKeepsOneSeries(t *testing.T) {
	srv, c := setup(t)
	srv.now = func() int64 { return midi("2026-12-27") }
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"p"}, "name": {"P"}})
	m := itoa(int64(c.ok("POST", ocsBase+"/projects/p/members", url.Values{"name": {"A"}}).(map[string]any)["id"].(float64)))
	v := url.Values{"what": {"Loyer"}, "amount": {"900"}, "timestamp": {itoa(midi("2026-10-05"))}, "payer": {m}, "payed_for": {m}, "repeat": {"m"}}
	bill := ocsBase + "/projects/p/bills/" + itoa(int64(c.ok("POST", ocsBase+"/projects/p/bills", v).(float64)))
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	v.Set("comment", "note")
	c.ok("PUT", bill, v)
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	bills, series := allBills(t, srv, "p"), 0
	for _, b := range bills {
		if b.Repeat != "n" {
			series++
		}
	}
	if len(bills) != 3 || series != 1 {
		t.Errorf("%d dépenses et %d séries, attendu 3 et 1", len(bills), series)
	}
	// Un autre pas ou un autre rythme est un vrai choix : il passe.
	v.Set("repeatfreq", "3")
	c.ok("PUT", bill, v)
	if b := c.ok("GET", bill, nil).(map[string]any); b["repeat"] != "m" {
		t.Errorf("nouveau pas perdu : %v", b["repeat"])
	}
	v.Set("repeat", "y")
	c.ok("PUT", bill, v)
	if b := c.ok("GET", bill, nil).(map[string]any); b["repeat"] != "y" {
		t.Errorf("nouveau rythme perdu : %v", b["repeat"])
	}
}

// Deux téléphones suppriment la même dépense : elle reste à la corbeille.
func TestSecondDeleteKeepsTrash(t *testing.T) {
	srv, c := setup(t)
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"p"}, "name": {"P"}})
	m := itoa(int64(c.ok("POST", ocsBase+"/projects/p/members", url.Values{"name": {"A"}}).(map[string]any)["id"].(float64)))
	id := c.ok("POST", ocsBase+"/projects/p/bills", url.Values{"what": {"x"}, "amount": {"5"}, "timestamp": {"1700000000"}, "payer": {m}, "payed_for": {m}, "repeat": {"n"}})
	bill := ocsBase + "/projects/p/bills/" + itoa(int64(id.(float64)))
	c.ok("DELETE", bill, nil)
	c.ok("DELETE", bill, nil)
	if ids, _ := srv.st.BillIDs("p", nil); len(ids) != 1 {
		t.Error("dépense effacée pour de bon")
	}
	c.ok("DELETE", bill+"?moveToTrash=false", nil)
	if ids, _ := srv.st.BillIDs("p", nil); len(ids) != 0 {
		t.Error("la suppression définitive demandée n'a pas eu lieu")
	}
}

// Ce que l'import refuserait n'entre pas : sinon le projet ne revient plus de son propre export.
func TestEntriesFitTheImport(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	id := itoa(ms[0].ID)
	for _, day := range []string{"0026-12-27", "1969-12-30", "2202-01-01"} {
		if code := alice.do("POST", "/p/maison/ajouter", url.Values{"amount": {"5"}, "what": {"x"}, "payer": {id}, "for": {id}, "date": {day}}).Code; code != http.StatusUnprocessableEntity {
			t.Errorf("date %s : %d", day, code)
		}
	}
	if code := alice.do("POST", "/p/maison/membres", url.Values{"id": {id}, "name": {"Alice"}, "weight": {"2000000"}, "activated": {"1"}}).Code; code != http.StatusUnprocessableEntity {
		t.Errorf("parts : %d", code)
	}
	if n := len(allBills(t, srv, "maison")); n != 0 {
		t.Errorf("%d dépense(s) enregistrée(s)", n)
	}

	srv2, c := setup(t)
	base := ocsBase + "/projects/p"
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"p"}, "name": {"P"}})
	m := itoa(int64(c.ok("POST", base+"/members", url.Values{"name": {"A"}}).(map[string]any)["id"].(float64)))
	good := url.Values{"what": {"x"}, "amount": {"5"}, "timestamp": {"1700000000"}, "payer": {m}, "payed_for": {m}, "repeat": {"n"}}
	bad := func(key, value string) url.Values {
		v := url.Values{}
		for k := range good {
			v.Set(k, good.Get(k))
		}
		v.Set(key, value)
		return v
	}
	long := strings.Repeat("a", 101)
	for _, rq := range []struct {
		method, path string
		v            url.Values
	}{
		{"POST", "/members", url.Values{"name": {long}}},
		{"POST", "/members", url.Values{"name": {"  "}}},
		{"POST", "/members", url.Values{"name": {"B"}, "weight": {"2000000"}}},
		{"PUT", "/members/" + m, url.Values{"name": {long}}},
		{"PUT", "/members/" + m, url.Values{"weight": {"2000000"}}},
		{"PUT", "", url.Values{"name": {long}}},
		{"PUT", "", url.Values{"currencyname": {strings.Repeat("a", 33)}}},
		{"POST", "/bills", bad("timestamp", "-1")},
		{"POST", "/bills", bad("amount", "1000000000")},
		{"POST", "/bills", bad("comment", strings.Repeat("a", 5001))},
		{"POST", "/bills", bad("what", strings.Repeat("a", 5001))},
	} {
		if code, _ := c.call(rq.method, base+rq.path, rq.v); code != 400 {
			t.Errorf("%s %s %.60v : %d", rq.method, rq.path, rq.v, code)
		}
	}
	id = itoa(int64(c.ok("POST", base+"/bills", good).(float64)))

	// Une date absurde déjà en base n'empêche pas de toucher au reste.
	if _, err := srv2.st.db.Exec(`UPDATE bills SET timestamp=-61000000000 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	c.ok("PUT", base+"/bills/"+id, url.Values{"comment": {"note"}})
}

// 20 000 dépenses, la limite de l'import, tiennent dans la taille permise.
func TestBigExportComesBack(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	var bills []*Bill
	var owers [][]int64
	for range maxImportBills {
		bills = append(bills, &Bill{ProjectID: "maison", What: "Courses", Amount: 12.5, Timestamp: 1_700_000_000, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1})
		owers = append(owers, []int64{ms[0].ID, ms[1].ID, ms[2].ID})
	}
	if err := srv.st.SaveBills(bills, owers); err != nil {
		t.Fatal(err)
	}
	data := alice.do("GET", "/p/maison/export.json", nil).Body.Bytes()
	if rec := alice.upload(data); rec.Code != http.StatusSeeOther {
		t.Errorf("import de %d octets : %d", len(data), rec.Code)
	}
}

// Une dépense répétée qui franchit le plafond prévient comme une dépense saisie.
func TestRepeatChecksBudget(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	id := itoa(ms[0].ID)
	srv.ntfyURL = "http://127.0.0.1:1/x"
	if err := srv.st.SetProjectNtfy("maison", true); err != nil {
		t.Fatal(err)
	}
	alice.post("/p/maison/budgets", url.Values{"budget-1": {"100"}})
	srv.now = func() int64 { return midi("2026-12-10") }
	alice.post("/p/maison/ajouter", url.Values{"amount": {"900"}, "what": {"Loyer"}, "payer": {id}, "for": {id}, "date": {"2026-12-05"}, "repeat": {"m"}, "cat": {"1"}})
	srv.now = func() int64 { return midi("2027-01-06") }
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	if fresh, _ := srv.st.MarkBudget("maison", 1, "2027-01", 100); fresh {
		t.Error("aucune alerte pour janvier")
	}
}
