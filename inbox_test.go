package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Un programme dépose des opérations avec le jeton d'un compte ; ce compte seul les trie, et une opération triée ne revient pas.
func TestInbox(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice, bob := browser{t, h, "alice"}, browser{t, h, "bob"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"bob"}, "weight": {"1"}, "activated": {"1"}, "user": {"bob"}})
	if _, err := srv.st.db.Exec(`UPDATE members SET user_id='bob' WHERE name='bob'`); err != nil {
		t.Fatal(err)
	}
	if level, err := srv.st.AccessLevel("bob", "maison"); err != nil || level < levelParticipant {
		if _, err := srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('maison','u','bob',?)`, levelParticipant); err != nil {
			t.Fatal(err)
		}
	}
	pw, err := srv.st.NewAppPassword("alice", "actual", 1)
	if err != nil {
		t.Fatal(err)
	}
	send := func(token, body string) (int, map[string]any) {
		code, got, _ := apiDo(t, h, token, "POST", "/projects/maison/inbox", body)
		return code, got
	}
	const two = `{"items":[{"id":"a","what":"Biocoop","date":"2026-12-20","amount":42.5,"category":"Courses"},{"id":"b","what":"","date":"2026-12-21","amount":3}]}`
	if code, got := send(pw, two); code != 200 || got["added"] != 2.0 || got["waiting"] != 2.0 {
		t.Fatalf("dépôt : %d %v", code, got)
	}
	// Le même dépôt, un montant corrigé : rien de plus, la ligne qui attend suit.
	if code, got := send(pw, strings.Replace(two, "42.5", "40.1", 1)); code != 200 || got["added"] != 0.0 || got["waiting"] != 2.0 {
		t.Fatalf("second dépôt : %d %v", code, got)
	}
	if _, bills := balancesOf(t, srv, "maison"); len(bills) != 0 {
		t.Fatalf("une dépense est née sans tri : %v", bills)
	}

	// Alice est prévenue, bob ne voit rien.
	wants(t, alice.page(base), "2 opérations à trier")
	if strings.Contains(bob.page(base), "à trier") || strings.Contains(bob.page(base+"/actual"), "Biocoop") {
		t.Error("bob voit les opérations d’alice")
	}
	if !strings.Contains(alice.page(base+"/actual?fichier=1"), `type="file"`) {
		t.Error("le tri d’un fichier n’est plus accessible")
	}

	f := actualForm(t, alice.page(base+"/actual"))
	if strings.Join(f["what"], "|") != "Biocoop|Opération" || strings.Join(f["ext"], "|") != "a|b" || len(f["pick"]) != 2 {
		t.Fatalf("tri : %v", f)
	}
	f["pick"] = []string{"0"}
	for range 2 { // un double envoi n'ajoute rien de plus
		if rec := alice.do("POST", base+"/actual/ajouter", f); rec.Code != 303 {
			t.Fatalf("ajout : %d %s", rec.Code, rec.Body)
		}
	}
	if bal, bills := balancesOf(t, srv, "maison"); len(bills) != 1 || bal["alice"] != 20.05 {
		t.Fatalf("%d dépenses, soldes %v", len(bills), bal)
	}
	// Tout est trié, même la ligne décochée, et le texte n'est pas gardé.
	if code, got := send(pw, two); code != 200 || got["added"] != 0.0 || got["waiting"] != 0.0 {
		t.Errorf("dépôt après le tri : %d %v", code, got)
	}
	var kept int
	if err := srv.st.db.QueryRow(`SELECT COUNT(*) FROM inbox WHERE what<>'' OR category<>''`).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("textes gardés : %d %v", kept, err)
	}
	// Bob ne peut pas marquer triée une opération d'alice.
	send(pw, `{"items":[{"id":"c","what":"Café","date":"2026-12-22","amount":2}]}`)
	g := actualForm(t, alice.page(base+"/actual"))
	g.Del("pick")
	bob.do("POST", base+"/actual/ajouter", g)
	if n, _ := srv.st.InboxCount("maison", "alice"); n != 1 {
		t.Errorf("bob a trié pour alice : %d", n)
	}
	if rec := alice.do("POST", base+"/actual/ajouter", g); rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "ok=sorted") {
		t.Errorf("tout décocher : %d %s", rec.Code, rec.Header().Get("Location"))
	}

	for name, body := range map[string]string{
		"vide": `{"items":[]}`, "sans id": `{"items":[{"date":"2026-12-20","amount":1}]}`, "date": `{"items":[{"id":"x","date":"20/12/2026","amount":1}]}`,
		"montant": `{"items":[{"id":"x","date":"2026-12-20","amount":-1}]}`, "zéro": `{"items":[{"id":"x","date":"2026-12-20","amount":0.001}]}`,
		"libellé": `{"items":[{"id":"x","date":"2026-12-20","amount":1,"what":"` + strings.Repeat("é", actualWhatMax+1) + `"}]}`,
	} {
		if code, _ := send(pw, body); code != http.StatusUnprocessableEntity {
			t.Errorf("%s : %d", name, code)
		}
	}
	ms, _ := srv.st.Members("maison", 0)
	_, l, _ := apiDo(t, h, pw, "POST", "/projects/maison/links", `{"member_id":`+itoa(ms[1].ID)+`,"access_level":2}`)
	guest, _ := l["url"].(string)
	if code, _ := send(guest[strings.LastIndex(guest, "/")+1:], two); code != http.StatusForbidden {
		t.Errorf("lien d’invité : %d", code)
	}
	mallory, _ := srv.st.NewAppPassword("mallory", "x", 1)
	if code, _ := send(mallory, two); code != http.StatusNotFound {
		t.Errorf("compte étranger au projet : %d", code)
	}
}
