package main

import (
	"net/url"
	"testing"
)

func TestAPIHistory(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	h, a := srv.routes(), itoa(ms[0].ID)
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := srv.st.NewAppPassword("mallory", "appli", 1)
	form := url.Values{"amount": {"12"}, "what": {"Pain"}, "payer": {a}, "for": {a}, "date": {"2026-12-10"}}
	alice.post("/p/maison/ajouter", form)
	id := itoa(allBills(t, srv, "maison")[0].ID)
	form.Set("amount", "15")
	alice.post("/p/maison/d/"+id, form)

	path := "/projects/maison/bills/" + id + "/history"
	code, obj, _ := apiDo(t, h, pw, "GET", path, nil)
	rows, _ := obj["entries"].([]any)
	if code != 200 || obj["complete"] != true || len(rows) != 2 {
		t.Fatalf("historique : %d %v", code, obj)
	}
	if e := rows[1].(map[string]any); e["did"] != "a modifié" || e["actor"] != "alice" {
		t.Errorf("modification : %v", e)
	}
	_, obj, _ = apiDo(t, h, pw, "GET", path, nil, "Accept-Language", "en")
	if e := obj["entries"].([]any)[1].(map[string]any); e["did"] == "a modifié" {
		t.Errorf("anglais demandé : %v", e)
	}
	if code, _, _ := apiDo(t, h, other, "GET", path, nil); code != 404 {
		t.Errorf("étranger : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "GET", "/projects/maison/bills/999/history", nil); code != 404 {
		t.Errorf("dépense inconnue : %d", code)
	}
}
