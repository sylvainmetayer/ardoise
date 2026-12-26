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

	// Une dépense, jamais deux : page restée ouverte bien après l'oubli des clés de double envoi.
	send(pw, `{"items":[{"id":"d","what":"Pain","date":"2026-12-23","amount":2}]}`)
	f = actualForm(t, alice.page(base+"/actual"))
	alice.do("POST", base+"/actual/ajouter", f)
	if _, err := srv.st.db.Exec(`DELETE FROM idempotency`); err != nil {
		t.Fatal(err)
	}
	if rec := alice.do("POST", base+"/actual/ajouter", f); !strings.Contains(rec.Header().Get("Location"), "ok=sorted-before") {
		t.Errorf("page restée ouverte : %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if _, bills := balancesOf(t, srv, "maison"); len(bills) != 2 {
		t.Errorf("%d dépenses au lieu de 2", len(bills))
	}
	// Enregistrement en échec : l'opération attend toujours.
	send(pw, `{"items":[{"id":"e","what":"Lait","date":"2026-12-23","amount":7}]}`)
	f = actualForm(t, alice.page(base+"/actual"))
	if _, err := srv.st.db.Exec(`CREATE TRIGGER panne BEFORE INSERT ON bills BEGIN SELECT RAISE(ABORT, 'panne'); END`); err != nil {
		t.Fatal(err)
	}
	if rec := alice.do("POST", base+"/actual/ajouter", f); rec.Code != 500 {
		t.Errorf("panne : %d", rec.Code)
	}
	if _, err := srv.st.db.Exec(`DROP TRIGGER panne`); err != nil {
		t.Fatal(err)
	}
	if n, _ := srv.st.InboxCount("maison", "alice"); n != 1 {
		t.Errorf("opération perdue par une panne : %d", n)
	}
	// Projet supprimé puis recréé sous le même nom : la même opération redevient une dépense.
	if err := srv.st.DeleteProject("maison"); err != nil {
		t.Fatal(err)
	}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"bob"}, "weight": {"1"}, "activated": {"1"}})
	send(pw, two)
	alice.do("POST", base+"/actual/ajouter", actualForm(t, alice.page(base+"/actual")))
	if _, bills := balancesOf(t, srv, "maison"); len(bills) != 2 {
		t.Errorf("projet recréé : %d dépenses au lieu de 2", len(bills))
	}
	// Un dépôt plein, aux textes longs, passe puis se trie d'un coup.
	var big []string
	for i := range actualMax {
		big = append(big, `{"id":"g`+itoa(int64(i))+`","date":"2026-12-20","amount":999999999.99,"what":"`+strings.Repeat("é", actualWhatMax)+`"}`)
	}
	if code, got := send(pw, `{"items":[`+strings.Join(big, ",")+`]}`); code != 200 || got["waiting"] != float64(actualMax) {
		t.Errorf("dépôt plein : %d %v", code, got)
	}
	f = actualForm(t, alice.page(base+"/actual"))
	f.Del("pick")
	if rec := alice.do("POST", base+"/actual/ajouter", f); rec.Code != 303 {
		t.Errorf("tri d’un dépôt plein : %d", rec.Code)
	}

	for name, body := range map[string]string{
		"trop grand": `{"items":[{"id":"x","date":"2026-12-20","amount":1000000000}]}`,
		"vide":       `{"items":[]}`, "sans id": `{"items":[{"date":"2026-12-20","amount":1}]}`, "date": `{"items":[{"id":"x","date":"20/12/2026","amount":1}]}`,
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
