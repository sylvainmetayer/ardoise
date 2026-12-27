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

func TestStatCols(t *testing.T) {
	now := time.Unix(at("2027-02-10"), 0)
	bills := []Bill{
		{Timestamp: at("2026-03-05"), Amount: 10, CategoryID: 1}, // premier mois de la fenêtre
		{Timestamp: at("2026-02-28"), Amount: 99, CategoryID: 1}, // hors fenêtre
		{Timestamp: at("2026-12-31"), Amount: 20, CategoryID: 1}, // fin d'année
		{Timestamp: at("2027-01-01"), Amount: 5, CategoryID: 2},  // bascule d'année
		{Timestamp: at("2027-01-15"), Amount: 7, CategoryID: 1},
		{Timestamp: at("2027-01-16"), Amount: 50, CategoryID: categoryReimburse}, // jamais compté
		{Timestamp: at("2027-02-10"), Amount: 1, CategoryID: 1},
		{Timestamp: at("2027-03-01"), Amount: 99, CategoryID: 1}, // futur hors fenêtre
	}
	day := func(s string) time.Time { return time.Unix(at(s), 0) }
	run := func(from, to time.Time) ([]statCol, bool) {
		return statCols(page{Lang: "fr"}, bills, from, to, now, url.Values.Encode)
	}
	cols, byYear := run(day("2027-01-01"), day("2027-01-31")) // un mois récent : les douze derniers, lui seul marqué
	if byYear || len(cols) != 12 || cols[0].Name != "mars 2026" || cols[11].Name != "février 2027" || cols[10].Short != "J" {
		t.Fatalf("mois : %v", cols)
	}
	for i, want := range map[int]float64{0: 10, 1: 0, 9: 20, 10: 12, 11: 1} {
		if cols[i].Total != want || cols[i].On != (i == 10) {
			t.Errorf("%s : %+v, attendu %v", cols[i].Name, cols[i], want)
		}
	}
	if cols[0].Pct != 50 || cols[10].Pct != 60 || cols[9].Pct != 100 || cols[1].Pct != 0 || cols[11].URL != "au=2027-02-28&du=2027-02-01&periode=dates" {
		t.Errorf("barres ou lien : %+v", cols)
	}
	if cols, _ = run(day("2025-06-01"), day("2025-06-30")); cols[0].Name != "janvier 2025" || cols[5].On != true || cols[6].On {
		t.Errorf("un mois ancien montre son année : %v", cols)
	}
	if cols, _ = run(day("2024-11-01"), day("2025-02-10")); cols[0].Name != "novembre 2024" || !cols[3].On || cols[4].On {
		t.Errorf("à cheval sur deux années : %v", cols)
	}
	// « Tout le projet » : treize mois de dépenses, donc une colonne par année ; douze au plus, une par mois.
	if cols, byYear = run(time.Unix(0, 0), time.Unix(1<<40, 0)); !byYear || len(cols) != 2 || cols[0].Total != 129 || cols[0].URL != "periode=2026" || cols[1].URL != "periode=annee" {
		t.Errorf("années : %v", cols)
	}
	old := append([]Bill{{Timestamp: at("2019-05-01"), Amount: 1, CategoryID: 1}}, bills...)
	if cols, _ = statCols(page{Lang: "fr"}, old, time.Unix(0, 0), time.Unix(1<<40, 0), now, url.Values.Encode); len(cols) != 9 || cols[1].Total != 0 || cols[1].Short != "’20" {
		t.Errorf("une année vide garde sa place : %v", cols)
	}
	if cols, _ = statCols(page{Lang: "fr"}, append([]Bill{{Timestamp: at("2010-05-01"), Amount: 1, CategoryID: 1}}, bills...), day("2011-01-01"), day("2013-12-31"), now, url.Values.Encode); cols[len(cols)-1].Name != "2013" || !cols[len(cols)-1].On {
		t.Errorf("une ancienne période de plusieurs années reste à l'écran : %v", cols)
	}
	bills = bills[2:]
	if cols, byYear = run(time.Unix(0, 0), time.Unix(1<<40, 0)); byYear || cols[0].Name != "décembre 2026" || cols[3].Total != 99 {
		t.Errorf("projet court : %v", cols)
	}
	bills = nil
	if cols, _ = run(now, now); cols != nil {
		t.Error("aucune dépense : pas de graphique")
	}
}

func TestStatsPage(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	srv.now = func() int64 { return at("2026-12-15") }
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	if strings.Contains(alice.page(base+"/stats"), `class="cols`) {
		t.Error("graphique affiché sans aucune dépense")
	}
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	alice.post(base+"/ajouter", url.Values{"amount": {"12.5"}, "what": {"Pain"}, "payer": {id}, "for": {id}, "date": {"2026-10-03"}})
	// Un mois sans dépense garde le graphique, pour en choisir un autre.
	wants(t, alice.page(base+"/stats?periode=mois"), "Aucune dépense sur cette période", "octobre 2026 : 12,50", "Les montants, mois par mois")
	// Une seule chose à la fois : chaque vue ne montre que la sienne, et les liens gardent la période.
	oct := base + "/stats?periode=dates&du=2026-10-01&au=2026-10-31"
	body := alice.page(oct)
	wants(t, alice.page(base+"/stats"), `name="du" type="date" value="2026-01-01"`, `value="2026-12-15"`)
	wants(t, body, "Octobre 2026", "Par catégorie", "au=2026-10-31&du=2026-10-01&periode=dates&vue=personnes#detail")
	if strings.Contains(body, "Par personne") || strings.Contains(body, "Plus grosses dépenses") {
		t.Error("la vue par catégorie montre aussi les autres")
	}
	wants(t, alice.page(oct+"&vue=personnes"), "Par personne", "A payé", "Sa part", `name="vue" value="personnes"`, "periode=tout&vue=personnes")
	wants(t, alice.page(oct+"&vue=depenses"), "Plus grosses dépenses", "03/10/2026", "Par moyen de paiement")
	wants(t, alice.do("GET", oct, nil, "Accept-Language", "en").Body.String(), "October 2026", "By category")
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
	wants(t, alice.page(base+"/reglages/plafonds"), "Plafonds du mois", `name="budget-`+c1+`"`)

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
	if loc := alice.post(base+"/budgets", url.Values{"budget-" + c1: {"100,50"}, "budget-" + c2: {""}}); loc != base+"/reglages/plafonds?ok=budgets" {
		t.Fatalf("arrivée : %q", loc)
	}
	wants(t, alice.page(base+"/reglages/plafonds"), `value="100.5"`)
	wants(t, alice.page(base+"/stats"), "Plafonds du mois", "0 % du plafond") // visibles avant la première dépense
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
	wants(t, body, "Plafond dépassé de 9,50 €", `num over"`, `<rect width="100"`)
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

// Ce que les répétitions ajouteront encore au mois : plusieurs passages, une fin, un mois suivant.
func TestUpcoming(t *testing.T) {
	until := "2026-12-17"
	out := upcoming([]Bill{
		{Timestamp: at("2026-12-10"), Amount: 10, CategoryID: 1, Repeat: "w", RepeatFreq: 1}, // le 17, le 24 et le 31
		{Timestamp: at("2026-11-20"), Amount: 5, CategoryID: 1, Repeat: "m", RepeatFreq: 1},  // le 20
		{Timestamp: at("2026-12-05"), Amount: 99, CategoryID: 1, Repeat: "m", RepeatFreq: 1}, // en janvier
		{Timestamp: at("2026-12-10"), Amount: 1, CategoryID: 2, Repeat: "w", RepeatFreq: 1, RepeatUntil: &until},
		{Timestamp: at("2026-12-10"), Amount: 99, CategoryID: 2, Repeat: "n"},
	}, time.Unix(at("2026-12-15"), 0))
	if len(out) != 2 || out[1] != 35 || out[2] != 1 {
		t.Errorf("à venir : %v", out)
	}
}

func TestBudgetUpcomingOnStats(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	srv.now = func() int64 { return at("2026-12-15") }
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	cats, _ := srv.st.Labels("maison", "categories", "a")
	ms, _ := srv.st.Members("maison", 0)
	c, id := itoa(cats[0].ID), itoa(ms[0].ID)
	alice.post("/p/maison/budgets", url.Values{"budget-" + c: {"100"}})
	alice.post("/p/maison/ajouter", url.Values{"amount": {"60"}, "what": {"x"}, "payer": {id}, "for": {id}, "date": {"2026-12-10"}, "cat": {c}, "repeat": {"b"}})
	wants(t, alice.page("/p/maison/stats"), "60 % du plafond", "à venir", "dépassement prévu de 20,00")
	alice.post("/p/maison/archiver", url.Values{"on": {"1"}})
	if strings.Contains(alice.page("/p/maison/stats"), "à venir") {
		t.Error("projet archivé : ses répétitions sont arrêtées")
	}
}

func TestUsualMonth(t *testing.T) {
	bill := func(day string, amount float64, cat int64) Bill {
		return Bill{Timestamp: at(day), Amount: amount, CategoryID: cat}
	}
	bills := []Bill{
		bill("2026-08-31", 500, 0), // premier mois du projet : hors moyenne
		bill("2026-09-01", 30, 1), bill("2026-11-30", 60, 1),
		bill("2026-10-10", 9, 2), bill("2026-10-10", 99, categoryReimburse),
		bill("2026-12-01", 99, 1), // le mois montré
	}
	byCat, total, n := usualMonth(bills, time.Unix(at("2026-12-15"), 0))
	if n != 3 || total != 33 || byCat[1] != 30 || byCat[2] != 3 {
		t.Errorf("habitude : %v %v %d", byCat, total, n)
	}
	if _, _, n = usualMonth(bills, time.Unix(at("2026-11-15"), 0)); n != 0 {
		t.Errorf("deux mois entiers suffisent : %d", n)
	}
	if _, _, n = usualMonth(nil, time.Unix(at("2026-11-15"), 0)); n != 0 {
		t.Errorf("projet vide : %d", n)
	}
}

func TestUsualOnStats(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	srv.now = func() int64 { return at("2026-12-15") }
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	cats, _ := srv.st.Labels("maison", "categories", "a")
	ms, _ := srv.st.Members("maison", 0)
	c, id := itoa(cats[0].ID), itoa(ms[0].ID)
	for _, day := range []string{"2026-08-10", "2026-09-10", "2026-10-10", "2026-11-10", "2026-12-10"} {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"60"}, "what": {"x"}, "payer": {id}, "for": {id}, "date": {day}, "cat": {c}})
	}
	wants(t, alice.page("/p/maison/stats?periode=mois"), "moyenne des 3 mois d’avant", "d’habitude 60,00")
	for _, q := range []string{"annee", "tout", "12m", "dates&du=2026-12-01&au=2026-12-10"} {
		if strings.Contains(alice.page("/p/maison/stats?periode="+q), "habitude") {
			t.Errorf("%s : pas un mois entier", q)
		}
	}
}
