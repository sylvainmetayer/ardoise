package main

import (
	"encoding/json"
	"net/http"
	"net/url"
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

func TestAPIv1Reglages(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.publicURL = "https://ardoise.example"
	h := srv.routes()
	token := func(user string, level int) string {
		if err := srv.st.EnsureUser(user); err != nil {
			t.Fatal(err)
		}
		if level > 0 && level < 5 {
			if err := srv.st.SetUserShare("maison", user, level); err != nil {
				t.Fatal(err)
			}
		}
		pw, err := srv.st.NewAppPassword(user, "appli", 1)
		if err != nil {
			t.Fatal(err)
		}
		return pw
	}
	admin, viewer, writer, manager := token("alice", 0), token("lea", levelViewer), token("paul", levelParticipant), token("marc", levelMaintainer)
	stranger := token("mallory", 0)
	alice.post("/p/maison/liens", url.Values{"member": {itoa(ms[1].ID)}, "level": {"2"}})
	links, _ := srv.st.Links("maison")
	guest := links[0].Token

	routes := []struct {
		method, path, body string
		need               int
	}{
		{"PATCH", "", `{}`, levelAdmin},
		{"GET", "/shares", "", levelAdmin},
		{"PUT", "/shares", `{}`, levelAdmin},
		{"GET", "/notifications", "", levelAdmin},
		{"PUT", "/notifications", `{}`, levelAdmin},
		{"DELETE", "/trash", "", levelMaintainer},
		{"DELETE", "/trash/999999", "", levelParticipant},
		{"POST", "/members/999999/claim", "", levelParticipant},
	}
	for _, x := range routes {
		for tok, level := range map[string]int{viewer: levelViewer, writer: levelParticipant, manager: levelMaintainer, admin: levelAdmin, guest: levelParticipant} {
			code, _, _ := apiDo(t, h, tok, x.method, "/projects/maison"+x.path, x.body)
			allowed := level >= x.need && !(tok == guest && (strings.HasSuffix(x.path, "/claim") || strings.HasPrefix(x.path, "/trash")))
			if (code == http.StatusForbidden) == allowed {
				t.Errorf("%s %s au niveau %d (invité %v) : %d", x.method, x.path, level, tok == guest, code)
			}
		}
		if code, _, _ := apiDo(t, h, stranger, x.method, "/projects/maison"+x.path, x.body); code != http.StatusNotFound {
			t.Errorf("%s %s d'un étranger : %d", x.method, x.path, code)
		}
	}
	want := func(tok, method, path, body string, code int, has string) {
		t.Helper()
		got, _, raw := apiDo(t, h, tok, method, "/projects/maison"+path, body)
		if got != code || !strings.Contains(string(raw), has) {
			t.Errorf("%s %s %s : %d %s", method, path, body, got, raw)
		}
	}
	want(admin, "PATCH", "", `{"name":"Chez nous","archived":true}`, 200, `"name":"Chez nous"`)
	if p, _ := srv.st.Project("maison"); p.ArchivedTs == nil || p.Name != "Chez nous" {
		t.Error("ni renommé ni archivé")
	}
	want(admin, "PATCH", "", `{"archived":false}`, 200, `"archived_at":null`)
	want(admin, "PATCH", "", `{"name":" "}`, 422, "")
	want(admin, "PUT", "/shares", `{"user_id":"mallory","access_level":2}`, 200, `{"access_level":2,"user_id":"mallory"}`)
	want(admin, "PUT", "/shares", `{"user_id":"mallory"}`, 422, "") // sans niveau, rien n'est retiré
	want(admin, "PUT", "/shares", `{"user_id":"alice","access_level":1}`, 422, "")
	want(admin, "PUT", "/shares", `{"user_id":"mallory","access_level":0}`, 200, `"others":["mallory"]`)
	want(admin, "PUT", "/notifications", `{"ntfy":true,"remind":"w"}`, 200, `"ntfy":true,"remind":"w"`)
	want(admin, "PUT", "/notifications", `{"remind":"x"}`, 422, "")
	want(writer, "POST", "/members/"+itoa(ms[1].ID)+"/claim", "", 200, `"user_id":"paul"`)
	want(writer, "POST", "/members/"+itoa(ms[2].ID)+"/claim", "", 422, "")

	for i := range 2 {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"3"}, "what": {"Essai" + itoa(int64(i))}, "payer": {itoa(ms[0].ID)}, "date": {"2026-12-09"}, "for": {itoa(ms[0].ID)}})
	}
	ids, _ := srv.st.BillIDs("maison", nil)
	want(writer, "DELETE", "/trash/"+itoa(ids[0]), "", 404, "") // pas à la corbeille : intacte
	alice.post("/p/maison/d/"+itoa(ids[0])+"/supprimer", nil)
	alice.post("/p/maison/d/"+itoa(ids[1])+"/supprimer", nil)
	want(writer, "DELETE", "/trash/"+itoa(ids[0]), "", 204, "")
	want(manager, "DELETE", "/trash", "", 204, "")
	if left, _ := srv.st.BillIDs("maison", nil); len(left) != 0 {
		t.Errorf("il reste %v", left)
	}
}
