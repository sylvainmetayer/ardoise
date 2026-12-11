package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAPIv1Gestion(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	srv.publicURL = "https://ardoise.example"
	h := srv.routes()
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}

	// Un projet : qui le crée en est administrateur et en fait partie.
	code, p, _ := apiDo(t, h, pw, "POST", "/projects", `{"name":" Week-end "}`)
	if code != http.StatusCreated || p["name"] != "Week-end" || p["access_level"] != float64(levelAdmin) {
		t.Fatalf("création du projet : %d %v", code, p)
	}
	pid := p["id"].(string)
	if got, _ := srv.st.Members(pid, 0); len(got) != 1 || got[0].Name != "alice" {
		t.Errorf("personnes du nouveau projet : %v", got)
	}
	if code, _, _ := apiDo(t, h, pw, "POST", "/projects", `{"name":""}`); code != http.StatusUnprocessableEntity {
		t.Errorf("projet sans nom : %d", code)
	}

	// Les personnes.
	base := "/projects/" + pid
	code, m, _ := apiDo(t, h, pw, "POST", base+"/members", `{"name":"Zoé","weight":2}`)
	if code != http.StatusCreated || m["name"] != "Zoé" || m["weight"] != 2.0 || m["activated"] != true {
		t.Fatalf("ajout d'une personne : %d %v", code, m)
	}
	mid := itoa(int64(m["id"].(float64)))
	if code, _, _ := apiDo(t, h, pw, "POST", base+"/members", `{"name":"Zoé"}`); code != http.StatusConflict {
		t.Errorf("nom en double : %d", code)
	}
	for _, bad := range []string{`{"name":"a/b"}`, `{"name":"x","weight":0}`, `{}`, `{"name":"x","inconnu":1}`} {
		if code, _, _ := apiDo(t, h, pw, "POST", base+"/members", bad); code != http.StatusUnprocessableEntity && code != http.StatusBadRequest {
			t.Errorf("personne refusée attendue pour %s : %d", bad, code)
		}
	}
	// Seuls les champs envoyés changent.
	code, m, _ = apiDo(t, h, pw, "PATCH", base+"/members/"+mid, `{"activated":false}`)
	if code != 200 || m["name"] != "Zoé" || m["weight"] != 2.0 || m["activated"] != false {
		t.Errorf("désactivation : %d %v", code, m)
	}
	if code, _, _ := apiDo(t, h, pw, "PATCH", base+"/members/999999", `{"name":"x"}`); code != http.StatusNotFound {
		t.Errorf("personne inconnue : %d", code)
	}

	// Les liens d'invité.
	code, l, _ := apiDo(t, h, pw, "POST", base+"/links", `{"member_id":`+mid+`,"access_level":2}`)
	if code != http.StatusCreated || l["label"] != "Zoé" || !strings.HasPrefix(l["url"].(string), "https://ardoise.example/i/") {
		t.Fatalf("lien d'invité : %d %v", code, l)
	}
	if code, _, _ := apiDo(t, h, pw, "POST", base+"/links", `{"member_id":`+mid+`,"access_level":4}`); code != http.StatusUnprocessableEntity {
		t.Errorf("lien administrateur : %d", code)
	}
	guest := strings.TrimPrefix(l["url"].(string), "https://ardoise.example/i/")
	// L'invité lit le projet, mais ne gère rien et ne lit pas les liens.
	if code, _, _ := apiDo(t, h, guest, "GET", base+"/sync", nil); code != 200 {
		t.Errorf("lecture par l'invité : %d", code)
	}
	for _, c := range [][2]string{{"GET", "/links"}, {"POST", "/links"}, {"POST", "/members"}, {"PUT", "/budgets"}} {
		if code, _, _ := apiDo(t, h, guest, c[0], base+c[1], `{}`); code != http.StatusForbidden {
			t.Errorf("invité %s %s : %d", c[0], c[1], code)
		}
	}
	if code, _, _ := apiDo(t, h, guest, "POST", "/projects", `{"name":"x"}`); code != http.StatusForbidden {
		t.Errorf("projet créé par un invité : %d", code)
	}
	_, _, raw := apiDo(t, h, pw, "GET", base+"/links", nil)
	var links []map[string]any
	if json.Unmarshal(raw, &links); len(links) != 1 {
		t.Errorf("liste des liens : %s", raw)
	}
	lid := itoa(int64(l["id"].(float64)))
	if code, _, _ := apiDo(t, h, pw, "DELETE", base+"/links/"+lid, nil); code != http.StatusNoContent {
		t.Errorf("retrait du lien : %d", code)
	}
	if code, _, _ := apiDo(t, h, guest, "GET", base+"/sync", nil); code != http.StatusUnauthorized {
		t.Errorf("lien retiré encore accepté : %d", code)
	}

	// Les plafonds, sur un projet qui a des catégories.
	rows, err := srv.budgetRows("maison")
	if err != nil || len(rows) == 0 {
		t.Fatalf("catégories de maison : %v %v", rows, err)
	}
	cat := itoa(rows[0].ID)
	_, _, raw = apiDo(t, h, pw, "PUT", "/projects/maison/budgets", `{"budgets":[{"category_id":`+cat+`,"amount":120.456}]}`)
	var caps []map[string]any
	if json.Unmarshal(raw, &caps); len(caps) != 1 || caps[0]["amount"] != 120.46 {
		t.Errorf("plafonds enregistrés : %s", raw)
	}
	if code, _, _ := apiDo(t, h, pw, "PUT", "/projects/maison/budgets", `{"budgets":[{"category_id":999999,"amount":1}]}`); code != http.StatusUnprocessableEntity {
		t.Errorf("plafond d'une catégorie inconnue : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "PUT", "/projects/maison/budgets", `{}`); code != http.StatusUnprocessableEntity {
		t.Errorf("plafonds sans liste : %d", code)
	}
	if caps, _ := srv.st.Budgets("maison"); len(caps) != 1 {
		t.Errorf("plafonds après un corps vide : %v", caps)
	}
	_, _, raw = apiDo(t, h, pw, "PUT", "/projects/maison/budgets", `{"budgets":[]}`)
	if json.Unmarshal(raw, &caps); len(caps) != 0 {
		t.Errorf("plafonds retirés : %s", raw)
	}
	// Quelqu'un qui n'est pas du projet ne le voit pas.
	other, _ := srv.st.NewAppPassword("mallory", "appli", 1)
	if code, _, _ := apiDo(t, h, other, "POST", base+"/members", `{"name":"x"}`); code != http.StatusNotFound {
		t.Errorf("étranger au projet : %d", code)
	}
	_ = ms
}
