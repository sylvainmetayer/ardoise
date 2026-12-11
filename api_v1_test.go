package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func apiGet(t *testing.T, h http.Handler, token, path string) (int, map[string]any, []any) {
	t.Helper()
	req := httptest.NewRequest("GET", apiV1+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var obj map[string]any
	var arr []any
	if json.Unmarshal(rec.Body.Bytes(), &obj) != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
			t.Fatalf("%s : réponse illisible : %s", path, rec.Body)
		}
	}
	return rec.Code, obj, arr
}

func TestAPIv1Read(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	h := srv.routes()
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	bobPw, _ := srv.st.NewAppPassword("bob", "appli", 1)
	mk := func(what string, deleted int64) Bill {
		b := Bill{ProjectID: "maison", What: what, Amount: 5, Timestamp: 100, PayerID: ms[0].ID, CategoryID: 1, PaymentMode: "n",
			Repeat: "n", RepeatFreq: 1, Deleted: deleted, LastChanged: srv.now()}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID, ms[1].ID}); err != nil {
			t.Fatal(err)
		}
		return b
	}
	mk("Pain", 0)
	mk("Jeté", 1)

	// Sans jeton, avec un mauvais jeton : 401, jamais de données.
	for _, token := range []string{"", "faux"} {
		if code, obj, _ := apiGet(t, h, token, "/projects"); code != http.StatusUnauthorized || obj["error"] == nil {
			t.Errorf("jeton %q : %d %v", token, code, obj)
		}
	}
	if code, me, _ := apiGet(t, h, pw, "/me"); code != 200 || me["kind"] != "account" || me["user"] != "alice" {
		t.Errorf("/me : %d %v", code, me)
	}
	code, _, projects := apiGet(t, h, pw, "/projects")
	if code != 200 || len(projects) != 1 || projects[0].(map[string]any)["id"] != "maison" || projects[0].(map[string]any)["access_level"] != float64(levelAdmin) {
		t.Fatalf("/projects : %d %v", code, projects)
	}
	// Un compte sans accès ne voit ni la liste ni le projet, et la réponse ne dit pas s'il existe.
	if _, _, list := apiGet(t, h, bobPw, "/projects"); len(list) != 0 {
		t.Errorf("bob voit des projets : %v", list)
	}
	for _, pid := range []string{"maison", "inconnu"} {
		if code, _, _ := apiGet(t, h, bobPw, "/projects/"+pid+"/sync"); code != http.StatusNotFound {
			t.Errorf("bob, %s : %d", pid, code)
		}
	}

	code, full, _ := apiGet(t, h, pw, "/projects/maison/sync")
	if code != 200 || len(full["members"].([]any)) != 3 || len(full["categories"].([]any)) == 0 || len(full["payment_modes"].([]any)) == 0 {
		t.Fatalf("sync : %d %v", code, full)
	}
	bills := full["bills"].([]any)
	if len(bills) != 2 || len(full["bill_ids"].([]any)) != 2 {
		t.Fatalf("sync complète : %d dépenses, ids %v", len(bills), full["bill_ids"])
	}
	deleted := 0
	for _, b := range bills {
		m := b.(map[string]any)
		if m["deleted"] == true {
			deleted++
		}
		if len(m["ower_ids"].([]any)) != 2 {
			t.Errorf("ower_ids : %v", m)
		}
	}
	if deleted != 1 {
		t.Errorf("la corbeille doit venir marquée deleted : %v", bills)
	}
	// Depuis next_since : rien de neuf, puis seulement la dépense ajoutée ; bill_ids reste complet.
	next := itoa(int64(full["next_since"].(float64)) + 1) // +1 : l'horloge de test avance à chaque lecture
	if _, inc, _ := apiGet(t, h, pw, "/projects/maison/sync?since="+next); len(inc["bills"].([]any)) != 0 || len(inc["bill_ids"].([]any)) != 2 {
		t.Errorf("sync sans changement : %v", inc)
	}
	mk("Lait", 0)
	if _, inc, _ := apiGet(t, h, pw, "/projects/maison/sync?since="+next); len(inc["bills"].([]any)) != 1 || len(inc["bill_ids"].([]any)) != 3 {
		t.Errorf("sync après un ajout : %v", inc)
	}
	if code, _, _ := apiGet(t, h, pw, "/projects/maison/sync?since=hier"); code != http.StatusBadRequest {
		t.Errorf("since invalide : %d", code)
	}

	// Lien d'invité : son jeton ouvre son projet et lui seul, au niveau du lien.
	alice.post("/p/maison/liens", url.Values{"member": {itoa(ms[1].ID)}, "level": {"1"}})
	alice.post("/projets", url.Values{"name": {"Autre"}})
	links, _ := srv.st.Links("maison")
	token := links[0].Token
	if code, me, _ := apiGet(t, h, token, "/me"); code != 200 || me["kind"] != "guest" || me["project_id"] != "maison" || me["member_id"] != float64(ms[1].ID) {
		t.Errorf("/me invité : %d %v", code, me)
	}
	if _, _, list := apiGet(t, h, token, "/projects"); len(list) != 1 || list[0].(map[string]any)["access_level"] != float64(levelViewer) {
		t.Errorf("/projects invité : %v", list)
	}
	if code, _, _ := apiGet(t, h, token, "/projects/maison/sync"); code != 200 {
		t.Errorf("sync invité : %d", code)
	}
	if code, _, _ := apiGet(t, h, token, "/projects/autre/sync"); code != http.StatusNotFound {
		t.Errorf("invité sur un autre projet : %d", code)
	}
}

// Les mauvais jetons répétés bloquent l'adresse, comme pour les mots de passe d'appli.
func TestAPIv1Limiter(t *testing.T) {
	srv, _ := setup(t)
	h := srv.routes()
	last := 0
	for i := 0; i < 40; i++ {
		last, _, _ = apiGet(t, h, "faux", "/me")
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("après 40 mauvais jetons : %d", last)
	}
}
