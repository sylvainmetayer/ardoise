package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func at(s string) int64 {
	d, _ := time.ParseInLocation("2006-01-02", s, time.Local)
	return d.Add(12 * time.Hour).Unix()
}

func TestEvolution(t *testing.T) {
	now := time.Unix(at("2027-02-10"), 0)
	rows := evolution([]Bill{
		{Timestamp: at("2026-03-05"), Amount: 10, CategoryID: 1}, // premier mois de la fenêtre
		{Timestamp: at("2026-02-28"), Amount: 99, CategoryID: 1}, // hors fenêtre
		{Timestamp: at("2026-12-31"), Amount: 20, CategoryID: 1}, // fin d'année
		{Timestamp: at("2027-01-01"), Amount: 5, CategoryID: 2},  // bascule d'année
		{Timestamp: at("2027-01-15"), Amount: 7, CategoryID: 1},
		{Timestamp: at("2027-01-16"), Amount: 50, CategoryID: categoryReimburse}, // jamais compté
		{Timestamp: at("2027-02-10"), Amount: 1, CategoryID: 1},
		{Timestamp: at("2027-03-01"), Amount: 99, CategoryID: 1}, // futur hors fenêtre
	}, now)
	if len(rows) != 12 || rows[0].Label != "03/2026" || rows[11].Label != "02/2027" || rows[9].Label != "12/2026" || rows[10].Label != "01/2027" {
		t.Fatalf("mois : %v", rows)
	}
	for i, want := range map[int]float64{0: 10, 1: 0, 9: 20, 10: 12, 11: 1} {
		if rows[i].Total != want {
			t.Errorf("mois %s : %v, attendu %v", rows[i].Label, rows[i].Total, want)
		}
	}
	if rows[10].byCat[1] != 7 || rows[10].byCat[2] != 5 || rows[0].Pct != 50 || rows[10].Pct != 60 || rows[9].Pct != 100 || rows[1].Pct != 0 {
		t.Errorf("ventilation ou barres : %+v %+v", rows[10], rows[0])
	}
}

func TestStatsEvolutionPage(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	srv.now = func() int64 { return at("2026-12-15") }
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	if strings.Contains(alice.page(base+"/stats"), "Évolution sur 12 mois") {
		t.Error("tableau affiché sans aucune dépense")
	}
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	alice.post(base+"/ajouter", url.Values{"amount": {"12.5"}, "what": {"Pain"}, "payer": {id}, "for": {id}, "date": {"2026-10-03"}})
	body := alice.page(base + "/stats?periode=mois")
	wants(t, body, "Évolution sur 12 mois", "<th scope=\"row\">10/2026", "12,50 €", "<th scope=\"row\">11/2026", "Aucune dépense", "<th scope=\"row\">01/2026")
	en := alice.do("GET", base+"/stats", nil, "Accept-Language", "en").Body.String()
	wants(t, en, "Last 12 months", "No expense")
}

// ntfyBox reçoit les notifications du serveur de test.
func ntfyBox(t *testing.T, srv *server) chan string {
	t.Helper()
	got := make(chan string, 10)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := new(strings.Builder)
		b := make([]byte, 1024)
		n, _ := r.Body.Read(b)
		buf.Write(b[:n])
		if strings.Contains(buf.String(), "plafond") { // les notifications ordinaires de dépense ne sont pas l'objet ici
			got <- buf.String() + "|" + r.Header.Get("Authorization")
		}
	}))
	t.Cleanup(ts.Close)
	srv.ntfyURL, srv.ntfyToken = ts.URL, "secret-token"
	return got
}

func expect(t *testing.T, got chan string, want ...string) {
	t.Helper()
	select {
	case m := <-got:
		wants(t, m, want...)
		if strings.Contains(m, "secret-token") && !strings.HasSuffix(m, "|Bearer secret-token") {
			t.Errorf("jeton dans le message : %s", m)
		}
		if i := strings.LastIndex(m, "|"); strings.Contains(m[:i], "secret-token") {
			t.Errorf("jeton dans le message : %s", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("aucune notification reçue")
	}
}

func silent(t *testing.T, got chan string) {
	t.Helper()
	select {
	case m := <-got:
		t.Fatalf("notification inattendue : %s", m)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestBudgetFormAndStats(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	srv.now = func() int64 { return at("2026-12-15") }
	h := srv.routes()
	alice, bob := browser{t, h, "alice"}, browser{t, h, "bob"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	cats, _ := srv.st.Labels("maison", "categories", "a")
	c1, c2 := itoa(cats[0].ID), itoa(cats[1].ID)
	wants(t, alice.page(base+"/reglages"), "Plafonds par catégorie", `name="budget-`+c1+`"`)

	// Valeurs refusées : rien n'est enregistré, l'erreur est rendue sur le champ, la saisie est gardée.
	for _, bad := range []string{"abc", "-5", "1e3", "NaN", "Inf", "1000000000"} {
		rec := alice.do("POST", base+"/budgets", url.Values{"budget-" + c1: {"50"}, "budget-" + c2: {bad}})
		body := rec.Body.String()
		if rec.Code != 422 {
			t.Errorf("%q : code %d", bad, rec.Code)
		}
		wants(t, body, `aria-invalid="true" aria-describedby="budget-`+c2+`-help"`, `value="`+bad+`"`, "corrige les champs signalés")
		if caps, _ := srv.st.Budgets("maison"); len(caps) != 0 {
			t.Errorf("%q : plafonds enregistrés malgré l'erreur : %v", bad, caps)
		}
	}
	// Droits : bob n'a aucun accès, un simple participant ne règle pas les plafonds.
	if rec := bob.do("POST", base+"/budgets", url.Values{"budget-" + c1: {"1"}}); rec.Code != 404 {
		t.Errorf("étranger : code %d", rec.Code)
	}
	srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('maison','u','bob',2)`)
	if rec := bob.do("POST", base+"/budgets", url.Values{"budget-" + c1: {"1"}}); rec.Code != 403 {
		t.Errorf("participant : code %d", rec.Code)
	}
	if caps, _ := srv.st.Budgets("maison"); len(caps) != 0 {
		t.Errorf("plafond écrit sans droit : %v", caps)
	}

	// Un plafond, un vide, puis 0 est permis.
	if loc := alice.post(base+"/budgets", url.Values{"budget-" + c1: {"100,50"}, "budget-" + c2: {""}}); loc != base+"/reglages?ok=budgets" {
		t.Fatalf("arrivée : %q", loc)
	}
	wants(t, alice.page(base+"/reglages"), `value="100.5"`)
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	add := func(amount, date string) {
		alice.post(base+"/ajouter", url.Values{"amount": {amount}, "what": {"x"}, "payer": {id}, "for": {id}, "date": {date}, "cat": {c1}})
	}
	add("40", "2026-12-02")
	add("500", "2026-11-20") // le mois d'avant ne compte pas
	body := alice.page(base + "/stats")
	wants(t, body, "Plafonds du mois", "40,00 €", "100,50 €", "39 % du plafond")
	add("70", "2026-12-03")
	body = alice.page(base + "/stats")
	wants(t, body, "Plafond dépassé de 9,50 €", `class="bar bar-over"`, `<rect width="100"`)
	wants(t, alice.do("GET", base+"/stats", nil, "Accept-Language", "en").Body.String(), "Over the limit by 9,50 €")
	// Vider le champ retire le plafond.
	alice.post(base+"/budgets", url.Values{"budget-" + c1: {""}})
	if strings.Contains(alice.page(base+"/stats"), "Plafonds du mois") {
		t.Error("plafond retiré mais toujours affiché")
	}
}

func TestBudgetAlerts(t *testing.T) {
	srv, c := setup(t)
	srv.userHeader = "Remote-User"
	day := "2026-12-15"
	srv.now = func() int64 { return at(day) }
	got := ntfyBox(t, srv)
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	cats, _ := srv.st.Labels("maison", "categories", "a")
	cat, other := cats[0], cats[1]
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	alice.post(base+"/budgets", url.Values{"budget-" + itoa(cat.ID): {"100"}})
	add := func(amount, date string, category int64) {
		alice.post(base+"/ajouter", url.Values{"amount": {amount}, "what": {"x"}, "payer": {id}, "for": {id}, "date": {date}, "cat": {itoa(category)}})
	}
	level := func() (string, int) {
		var m string
		var l int
		srv.st.db.QueryRow(`SELECT notified_month, notified_level FROM budgets WHERE project_id='maison'`).Scan(&m, &l)
		return m, l
	}

	// Notifications désactivées pour le projet : rien ne part, rien n'est mémorisé.
	add("90", day, cat.ID)
	silent(t, got)
	if m, l := level(); l != 0 || m != "" {
		t.Fatalf("seuil mémorisé alors que ntfy est désactivé : %s %d", m, l)
	}
	srv.st.SetProjectNtfy("maison", true)
	// Même activées, une dépense d'une autre catégorie ne dit rien.
	add("500", day, other.ID)
	silent(t, got)
	// 90 + 1 : 91 % ≥ 80 %, une seule notification, avec le nom, le dépensé et le plafond.
	add("1", day, cat.ID)
	expect(t, got, "« "+*cat.Name+" »", "80 %", "91,00 €", "100,00 €", "Maison")
	add("2", day, cat.ID) // encore sous 100 % : rien
	silent(t, got)
	// Une dépense dans le passé ne déclenche rien.
	add("500", "2026-11-03", cat.ID)
	silent(t, got)
	// Franchir 100 % par l'API Cospend : une notification, puis plus rien.
	api := ocsBase + "/projects/maison/bills"
	c.ok("POST", api, url.Values{"date": {day}, "what": {"api"}, "payer": {id}, "payedFor": {id}, "repeat": {"n"}, "amount": {"10"}, "categoryId": {itoa(cat.ID)}})
	expect(t, got, "100 %", "103,00 €")
	c.ok("POST", api, url.Values{"date": {day}, "what": {"api"}, "payer": {id}, "payedFor": {id}, "repeat": {"n"}, "amount": {"10"}, "categoryId": {itoa(cat.ID)}})
	silent(t, got)
	// Modifier une dépense par l'API ne renotifie pas non plus.
	bills, _ := srv.st.Bills("maison", BillFilter{CategoryID: &cat.ID})
	c.ok("PUT", api+"/"+itoa(bills[len(bills)-1].ID), url.Values{"amount": {"11"}})
	silent(t, got)
	// Le mois suivant, la mémoire repart de zéro.
	day = "2027-01-10"
	add("85", day, cat.ID)
	expect(t, got, "80 %", "85,00 €")
	// Une modification qui fait franchir le seuil par l'API notifie aussi.
	add("1", day, cat.ID)
	silent(t, got)
	c.ok("PUT", api+"/"+itoa(lastBill(t, srv, cat.ID).ID), url.Values{"amount": {"30"}})
	expect(t, got, "100 %", "115,00 €")
	// Changer le plafond remet la surveillance à zéro.
	alice.post(base+"/budgets", url.Values{"budget-" + itoa(cat.ID): {"200"}})
	if _, l := level(); l != 0 {
		t.Errorf("seuil gardé après changement du plafond : %d", l)
	}
}

func lastBill(t *testing.T, srv *server, cat int64) Bill {
	t.Helper()
	bills, err := srv.st.Bills("maison", BillFilter{CategoryID: &cat})
	if err != nil || len(bills) == 0 {
		t.Fatal(err)
	}
	return bills[len(bills)-1]
}

func TestBudgetDeletedWithProject(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	cats, _ := srv.st.Labels("maison", "categories", "a")
	if err := srv.st.SetBudgets("maison", []int64{cats[0].ID}, map[int64]float64{cats[0].ID: 5}); err != nil {
		t.Fatal(err)
	}
	if err := srv.st.DeleteProject("maison"); err != nil {
		t.Fatal(err)
	}
	var n int
	srv.st.db.QueryRow(`SELECT COUNT(*) FROM budgets`).Scan(&n)
	if n != 0 {
		t.Errorf("%d plafonds restent après la suppression du projet", n)
	}
}

// -ntfy-lang en : chaque phrase de notification a sa traduction.
func TestNtfySentencesTranslated(t *testing.T) {
	for k, a := range actions {
		if a[1] != "" && en[a[1]] == "" {
			t.Errorf("notification %q sans anglais", k)
		}
	}
	for _, s := range []string{"Catégorie « %s » : %d %% du plafond du mois atteint (%s sur %s) dans %s", "Rappel : soldes à régler dans %s", "%s doit %s à %s"} {
		if en[s] == "" {
			t.Errorf("%q sans anglais", s)
		}
	}
}
