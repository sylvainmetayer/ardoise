package main

import (
	"html"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// petiteSetup : un serveur de test avec alice, son projet « Maison » (alice, Zoé, Yann) et le navigateur d'alice.
func petiteSetup(t *testing.T) (*server, browser, []Member) {
	t.Helper()
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	for _, n := range []string{"Zoé", "Yann"} {
		alice.post("/p/maison/membres", url.Values{"id": {"0"}, "name": {n}, "weight": {"1"}, "activated": {"1"}})
	}
	all, _ := srv.st.Members("maison", 0)
	var ms []Member // dans l'ordre de création : alice, Zoé, Yann (la base les rend par nom)
	for _, n := range []string{"alice", "Zoé", "Yann"} {
		for _, m := range all {
			if m.Name == n {
				ms = append(ms, m)
			}
		}
	}
	return srv, alice, ms
}

func allBills(t *testing.T, srv *server, pid string) []Bill {
	t.Helper()
	zero := int64(0)
	bills, err := srv.st.Bills(pid, BillFilter{Deleted: &zero})
	if err != nil {
		t.Fatal(err)
	}
	return bills
}

func TestParseExpr(t *testing.T) {
	for in, want := range map[string]float64{
		"12,50": 12.5, "12,50+8": 20.5, "3*4,20": 12.6, "50-5,5": 44.5, " 1 234,5 € ": 1234.5, "2+3*4": 14, "10-2-3": 5, "0.5+.25": 0.75, "2*3*4": 24,
	} {
		if got, ok := parseExpr(in); !ok || math.Abs(got-want) > 1e-9 {
			t.Errorf("parseExpr(%q) = %v %v, attendu %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"1/0", "2**3", "-5", "+5", "abc", "12 euros", "(1+2)", "0", "3-3", "3-5", "1e3", "", "12+", "*3", "1.2.3", ".", "NaN", "Inf",
		"999999999+1", "1000000*1000", strings.Repeat("9", 400), "5 - -3", "1,5,5"} {
		if got, ok := parseExpr(in); ok {
			t.Errorf("parseExpr(%q) = %v accepté", in, got)
		}
	}
}

func TestAmountExpressionInForm(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	base, id := "/p/maison", itoa(ms[0].ID)
	form := func(amount, what string) url.Values {
		return url.Values{"amount": {amount}, "what": {what}, "payer": {id}, "for": {id}, "date": {"2026-12-10"}}
	}
	if loc := alice.post(base+"/ajouter", form("12,50+8", "Pain")); loc != base+"?ok=added" {
		t.Fatalf("arrivée : %q", loc)
	}
	if b := allBills(t, srv, "maison"); len(b) != 1 || b[0].Amount != 20.5 {
		t.Fatalf("dépenses : %+v", b)
	}
	for _, bad := range []string{"1/0", "2**3", "-5", "texte", "(2+3)", "0", "4-4"} {
		rec := alice.do("POST", base+"/ajouter", form(bad, "Refusée"))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%q : code %d", bad, rec.Code)
		}
		wants(t, rec.Body.String(), `aria-invalid="true"`, `aria-describedby="amount-hint amount-help"`, "ou un calcul")
	}
	if len(allBills(t, srv, "maison")) != 1 {
		t.Error("un montant refusé a enregistré une dépense")
	}
	// Une erreur ailleurs : le calcul est réaffiché résolu.
	rec := alice.do("POST", base+"/ajouter", form("3*4,20", ""))
	if rec.Code != 422 {
		t.Fatalf("code %d", rec.Code)
	}
	wants(t, rec.Body.String(), `value="12,6"`, `inputmode="decimal"`)
}

func TestPercentSplit(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	base := "/p/maison"
	form := func(amount string, pcts ...string) url.Values {
		v := url.Values{"amount": {amount}, "what": {"Resto"}, "payer": {itoa(ms[0].ID)}, "date": {"2026-12-10"}, "split": {"pct"}}
		for i, p := range pcts {
			v.Set("part-"+itoa(ms[i].ID), p)
		}
		return v
	}
	// Total différent de 100 : refusé, rien n'est écrit, l'erreur est liée au champ.
	for _, pcts := range [][]string{{"50", "40", "20"}, {"33", "33", "33"}, {"33,33", "33,33", "33,3"}, {"abc", "50", "50"}} {
		rec := alice.do("POST", base+"/ajouter", form("100", pcts...))
		if rec.Code != 422 {
			t.Errorf("%v : code %d", pcts, rec.Code)
		}
		wants(t, rec.Body.String(), `aria-describedby="parts-note parts-help"`, `aria-invalid="true"`, `<option value="pct" selected>`)
	}
	if len(allBills(t, srv, "maison")) != 0 {
		t.Fatal("un total refusé a enregistré des dépenses")
	}
	// 33,33 / 33,33 / 33,34 : la somme des parts fait le montant, au centime.
	for _, amount := range []string{"100", "10", "0,10", "99,99", "7"} {
		before := len(allBills(t, srv, "maison"))
		alice.post(base+"/ajouter", form(amount, "33,33", "33,33", "33,34"))
		got := allBills(t, srv, "maison")[before:]
		if len(got) != 3 {
			t.Fatalf("%s : %d dépenses", amount, len(got))
		}
		cents, want := int64(0), 0.0
		for _, b := range got {
			cents += int64(math.Round(b.Amount * 100))
		}
		want, _ = parseAmount(amount)
		if cents != int64(math.Round(want*100)) {
			t.Errorf("%s : les parts font %d centimes", amount, cents)
		}
	}
	// 100 € : exactement 33,33 / 33,33 / 33,34, chacun une dépense simple, comme « montants à la main ».
	byOwer := func(bills []Bill) map[int64]float64 {
		out := map[int64]float64{}
		for _, b := range bills {
			if len(b.OwerIDs) != 1 || !strings.HasSuffix(b.What, ")") {
				t.Errorf("dépense : %+v", b)
				continue
			}
			out[b.OwerIDs[0]] = b.Amount
		}
		return out
	}
	if m := byOwer(allBills(t, srv, "maison")[:3]); m[ms[0].ID] != 33.33 || m[ms[1].ID] != 33.33 || m[ms[2].ID] != 33.34 {
		t.Errorf("100 € : %v", m)
	}
	// 10 € : 3,333 arrondi trois fois à 3,33 laisse un centime, pour celui qui a le plus gros pourcentage.
	if m := byOwer(allBills(t, srv, "maison")[3:6]); m[ms[0].ID] != 3.33 || m[ms[1].ID] != 3.33 || m[ms[2].ID] != 3.34 {
		t.Errorf("10 € : %v", m)
	}
	// Tolérance d'un centième : 99,99 passe, une personne à 0 % n'a pas de dépense.
	alice.post(base+"/ajouter", form("50", "50", "49,99", "0"))
	if len(allBills(t, srv, "maison")) != 17 {
		t.Errorf("dépenses : %d", len(allBills(t, srv, "maison")))
	}
}

func TestProjectsTotal(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	alice.post("/projets", url.Values{"name": {"Voyage"}})
	vm, _ := srv.st.Members("voyage", 0)
	alice.post("/p/voyage/membres", url.Values{"id": {"0"}, "name": {"Léa"}, "weight": {"1"}, "activated": {"1"}})
	vm, _ = srv.st.Members("voyage", 0)
	pay := func(pid string, payer, other Member, amount string) {
		alice.post("/p/"+pid+"/ajouter", url.Values{"amount": {amount}, "what": {"x"}, "payer": {itoa(payer.ID)}, "for": {itoa(payer.ID), itoa(other.ID)}, "date": {"2026-12-10"}})
	}
	total := func() string { return html2(alice.page("/projets")) }
	// Rien de dû : l'équilibre, en toutes lettres.
	wants(t, total(), "En tout : tu es à l’équilibre")
	pay("maison", ms[0], ms[1], "30") // alice : + 15
	pay("voyage", vm[1], vm[0], "10") // alice : − 5
	wants(t, total(), "En tout : on te doit "+money(10))
	wants(t, alice.do("GET", "/projets", nil, "Accept-Language", "en").Body.String(), "In total: you are owed "+money(10))
	pay("voyage", vm[1], vm[0], "20") // alice : − 10 de plus, soit − 15 ; total 0
	wants(t, total(), "En tout : tu es à l’équilibre")
	pay("voyage", vm[1], vm[0], "10") // − 20 ; total − 5
	wants(t, total(), "En tout : tu dois "+money(5))
	// Un projet archivé n'entre pas dans la somme : il reste Maison seul, + 15.
	p, _ := srv.st.Project("voyage")
	ts := int64(5)
	p.ArchivedTs = &ts
	srv.st.SaveProject(&p, false)
	wants(t, total(), "En tout : on te doit "+money(15))
	// Équilibre exact.
	pay("maison", ms[1], ms[0], "30") // alice : − 15 → 0
	wants(t, total(), "En tout : tu es à l’équilibre")
	// Aucun projet ne la rattache à une personne : pas de ligne.
	srv.st.db.Exec(`UPDATE members SET user_id=NULL WHERE user_id='alice'`)
	if body := alice.page("/projets"); strings.Contains(body, "En tout") {
		t.Error("ligne affichée sans personne rattachée")
	}
}

func html2(s string) string { return strings.NewReplacer("&#43;", "+", "&nbsp;", " ").Replace(s) }

// remindBox reçoit tous les messages ntfy du serveur de test, avec leur en-tête d'autorisation.
func remindBox(t *testing.T, srv *server) chan string {
	t.Helper()
	got := make(chan string, 10)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 2048)
		n, _ := r.Body.Read(b)
		got <- string(b[:n]) + "|" + r.Header.Get("Click") + "|" + r.Header.Get("Authorization")
	}))
	t.Cleanup(ts.Close)
	srv.ntfyURL, srv.ntfyToken, srv.publicURL = ts.URL, "secret-token", "https://ardoise.example"
	return got
}

func TestReminders(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	now := at("2026-12-01")
	srv.now = func() int64 { return now }
	got := remindBox(t, srv)
	// Zoé a payé 30 pour elle et alice : alice lui doit 15.
	alice.post("/p/maison/ajouter", url.Values{"amount": {"30"}, "what": {"x"}, "payer": {itoa(ms[1].ID)}, "for": {itoa(ms[0].ID), itoa(ms[1].ID)}, "date": {"2026-12-01"}})
	silentAll := func() {
		t.Helper()
		select {
		case m := <-got:
			t.Fatalf("message inattendu : %s", m)
		case <-time.After(150 * time.Millisecond):
		}
	}
	at2 := func(d time.Duration) { now = at("2026-12-01") + int64(d.Seconds()) }
	day := 24 * time.Hour

	// Réglage par le web : réservé aux admins, et valeur inconnue = jamais.
	srv.st.EnsureUser("bob")
	srv.st.SetUserShare("maison", "bob", levelMaintainer)
	if rec := (browser{t, srv.routes(), "bob"}).do("POST", "/p/maison/rappel", url.Values{"remind": {"w"}}); rec.Code != 403 {
		t.Errorf("réglage par un non-admin : %d", rec.Code)
	}
	if loc := alice.post("/p/maison/rappel", url.Values{"remind": {"zzz"}}); loc != "/p/maison/reglages/notifications?ok=remind" {
		t.Errorf("arrivée : %q", loc)
	}
	if v, _ := srv.st.ProjectRemind("maison"); v != "" {
		t.Errorf("valeur inconnue enregistrée : %q", v)
	}
	// Notifications du projet désactivées : rien ne part, la date de rappel n'avance pas.
	alice.post("/p/maison/rappel", url.Values{"remind": {"w"}})
	wants(t, alice.page("/p/maison/reglages/notifications"), `<option value="w" selected>`, "Rappeler les soldes à régler")
	at2(30 * day)
	srv.runReminders()
	silentAll()
	if r, _ := srv.st.Reminders(); len(r) != 1 || r[0].Last != now-30*86400 {
		t.Fatalf("rappel : %+v (maintenant %d)", r, now)
	}
	// Activé : l'échéance compte depuis l'activation du rappel (le 1er), pas avant.
	srv.st.SetProjectNtfy("maison", true)
	at2(6 * day)
	srv.runReminders()
	silentAll()
	// Remise du compteur au 1er décembre par l'activation ci-dessus : une semaine plus tard, un seul message.
	srv.st.db.Exec(`UPDATE projects SET reminded_ts=? WHERE id='maison'`, at("2026-12-01"))
	at2(7 * day)
	srv.runReminders()
	select {
	case m := <-got:
		wants(t, m, "Rappel : soldes à régler dans Maison", "alice doit "+money(15)+" à Zoé", "/p/maison")
		if strings.Contains(strings.SplitN(m, "|", 2)[0], "secret-token") || strings.Contains(m, "/i/") {
			t.Errorf("jeton ou lien d'invité dans le message : %s", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("aucun rappel à l'échéance")
	}
	// Pas deux fois : ni tout de suite, ni après un « redémarrage » (tout vient de la base).
	srv.runReminders()
	at2(7*day + time.Hour)
	srv.runReminders()
	srv.runReminders()
	silentAll()
	// Chaque semaine : le suivant, une semaine après l'envoi.
	at2(14 * day)
	srv.runReminders()
	if m := <-got; !strings.Contains(m, "alice doit "+money(15)) {
		t.Errorf("deuxième rappel : %s", m)
	}
	// Plus de solde : pas de message, même à l'échéance.
	alice.post("/p/maison/rembourser", url.Values{"from": {itoa(ms[0].ID)}, "to": {itoa(ms[1].ID)}, "amount": {"15"}})
	<-got // la notification ordinaire du remboursement
	at2(30 * day)
	srv.runReminders()
	silentAll()
	// Chaque mois : rien au bout de 30 jours, un message au bout d'un mois civil.
	alice.post("/p/maison/ajouter", url.Values{"amount": {"30"}, "what": {"y"}, "payer": {itoa(ms[1].ID)}, "for": {itoa(ms[0].ID), itoa(ms[1].ID)}, "date": {"2026-12-30"}})
	<-got // la notification ordinaire de la dépense
	srv.st.SetProjectRemind("maison", "m", now)
	srv.st.MarkReminded("maison", at("2026-12-31"))
	now = at("2027-01-30")
	srv.runReminders()
	silentAll()
	now = at("2027-01-31")
	srv.runReminders()
	if m := <-got; !strings.Contains(m, "alice doit "+money(15)) {
		t.Errorf("rappel mensuel : %s", m)
	}
	// Un projet archivé n'est pas relancé.
	p, _ := srv.st.Project("maison")
	ts := int64(5)
	p.ArchivedTs = &ts
	srv.st.SaveProject(&p, false)
	now = at("2027-06-01")
	srv.runReminders()
	silentAll()
}

func TestMoveBill(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-12-10") }
	alice.post("/projets", url.Values{"name": {"Vacances"}})
	alice.post("/p/vacances/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	vm, _ := srv.st.Members("vacances", 0)
	// Dans Vacances : le nom de Zoé s'écrit autrement (casse, espaces de bord), alice y est déjà.
	z := vm[1]
	z.Name = "  ZOÉ "
	srv.st.SaveMember(&z)
	cats, _ := srv.st.Labels("maison", "categories", "a")
	pms, _ := srv.st.Labels("maison", "payment_modes", "a")
	vcats, _ := srv.st.Labels("vacances", "categories", "a")
	vpms, _ := srv.st.Labels("vacances", "payment_modes", "a")
	srv.st.AddLabel("maison", "categories", Label{Name: sp("Spécial")})
	cats, _ = srv.st.Labels("maison", "categories", "a")
	special := cats[len(cats)-1]

	mk := func(what string, cat, pm int64, owers ...int64) Bill {
		b := Bill{ProjectID: "maison", What: what, Amount: 42.5, Timestamp: at("2026-12-05"), PayerID: ms[1].ID, CategoryID: cat, PaymentModeID: pm,
			PaymentMode: "c", Repeat: "m", RepeatFreq: 1, LastChanged: 1}
		if err := srv.st.SaveBill(&b, owers); err != nil {
			t.Fatal(err)
		}
		return b
	}
	move := func(b browser, path string, to string) *httptest.ResponseRecorder {
		return b.do("POST", path, url.Values{"to": {to}})
	}
	billPath := func(b Bill) string { return "/p/maison/d/" + itoa(b.ID) }

	// Nominal.
	b := mk("Pizza", cats[0].ID, pms[0].ID, ms[0].ID, ms[1].ID)
	wants(t, alice.page(billPath(b)), "Déplacer vers…", `<option value="vacances">Vacances</option>`)
	rec := move(alice, billPath(b)+"/deplacer", "vacances")
	if rec.Code != 303 || rec.Header().Get("Location") != "/p/vacances?ok=moved" {
		t.Fatalf("déplacement : %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	wants(t, alice.page("/p/vacances?ok=moved"), "Dépense déplacée ici.")
	if _, err := srv.st.Bill("maison", b.ID); err != errNotFound {
		t.Errorf("la dépense reste dans l'origine (corbeille comprise) : %v", err)
	}
	got := allBills(t, srv, "vacances")
	if len(got) != 1 {
		t.Fatalf("destination : %+v", got)
	}
	g := got[0]
	if g.What != "Pizza" || g.Amount != 42.5 || g.Timestamp != b.Timestamp || g.PayerID != vm[1].ID || g.Repeat != "n" || g.Deleted != 0 ||
		g.CategoryID != vcats[0].ID || g.PaymentModeID != vpms[0].ID || g.PaymentMode != "c" || len(g.OwerIDs) != 2 {
		t.Errorf("dépense déplacée : %+v (catégories %v, moyens %v)", g, vcats[0].ID, vpms[0].ID)
	}
	for _, id := range g.OwerIDs {
		if id != vm[0].ID && id != vm[1].ID {
			t.Errorf("bénéficiaire hors destination : %d", id)
		}
	}
	jo, _ := srv.st.Journal("maison", 5)
	jd, _ := srv.st.Journal("vacances", 5)
	if jo[0].Action != "moveout" || jd[0].Action != "movein" || !strings.Contains(jo[0].What, "Vacances") || !strings.Contains(jd[0].What, "Maison") {
		t.Errorf("journal : %+v %+v", jo[0], jd[0])
	}
	wants(t, alice.page("/p/vacances/journal"), "a reçu d’un autre projet")

	// Catégorie sans équivalent : vide ; une catégorie « Remboursement » reste telle quelle.
	b2 := mk("Spécial", special.ID, 0, ms[0].ID)
	if rec := move(alice, billPath(b2)+"/deplacer", "vacances"); rec.Code != 303 {
		t.Fatalf("code %d", rec.Code)
	}
	if got := allBills(t, srv, "vacances"); got[len(got)-1].CategoryID != 0 || got[len(got)-1].PaymentModeID != 0 {
		t.Errorf("sans équivalent : %+v", got[len(got)-1])
	}

	// Personne manquante : message qui la nomme, et rien ne change.
	b3 := mk("Avec Yann", cats[0].ID, 0, ms[0].ID, ms[2].ID)
	before := len(allBills(t, srv, "vacances"))
	rec = move(alice, billPath(b3)+"/deplacer", "vacances")
	if rec.Code != 422 {
		t.Fatalf("code %d", rec.Code)
	}
	wants(t, rec.Body.String(), "Yann", "Vacances")
	if _, err := srv.st.Bill("maison", b3.ID); err != nil || len(allBills(t, srv, "vacances")) != before {
		t.Error("un déplacement refusé a modifié les projets")
	}
	// Nom en double dans la destination : ambigu, refusé.
	srv.st.SaveMember(&Member{ProjectID: "vacances", Name: "zoé", Weight: 1, Activated: true})
	b4 := mk("Ambigu", 0, 0, ms[1].ID)
	if rec := move(alice, billPath(b4)+"/deplacer", "vacances"); rec.Code != 422 || len(allBills(t, srv, "vacances")) != before {
		t.Errorf("nom en double : %d", rec.Code)
	}

	// Projet de destination inconnu, ou le même, ou archivé.
	if rec := move(alice, billPath(b3)+"/deplacer", "nope"); rec.Code != 404 {
		t.Errorf("projet inconnu : %d", rec.Code)
	}
	if rec := move(alice, billPath(b3)+"/deplacer", "maison"); rec.Code != 422 {
		t.Errorf("même projet : %d", rec.Code)
	}

	// Droits : bob lit l'origine seulement, ou y écrit sans pouvoir écrire à l'arrivée.
	srv.st.EnsureUser("bob")
	bob := browser{t, srv.routes(), "bob"}
	b5 := mk("Droits", cats[0].ID, 0, ms[1].ID)
	srv.st.SaveMember(&Member{ProjectID: "maison", Name: "Bob", Weight: 1, Activated: true})
	for _, c := range []struct{ from, to, code int }{{1, 2, 403}, {2, 1, 403}, {2, 0, 404}, {1, 1, 403}} {
		srv.st.SetUserShare("maison", "bob", c.from)
		srv.st.SetUserShare("vacances", "bob", c.to)
		rec := move(bob, billPath(b5)+"/deplacer", "vacances")
		if rec.Code != c.code {
			t.Errorf("origine %d, arrivée %d : %d au lieu de %d", c.from, c.to, rec.Code, c.code)
		}
	}
	if _, err := srv.st.Bill("maison", b5.ID); err != nil {
		t.Error("une dépense refusée a disparu")
	}
	// Le formulaire n'est proposé que si les deux droits y sont.
	srv.st.SetUserShare("maison", "bob", 2)
	srv.st.SetUserShare("vacances", "bob", 1)
	if strings.Contains(bob.page(billPath(b5)), "Déplacer vers") {
		t.Error("formulaire proposé sans droit d'ajout à l'arrivée")
	}
	srv.st.SetUserShare("vacances", "bob", 2)
	wants(t, bob.page(billPath(b5)), "Déplacer vers…")

	// Invité : ni formulaire, ni route.
	if err := srv.st.NewLink("maison", "Zoé", 2, &ms[1].ID); err != nil {
		t.Fatal(err)
	}
	links, _ := srv.st.Links("maison")
	g0 := "/i/" + links[0].Token + "/d/" + itoa(b5.ID)
	guest := browser{t, srv.routes(), ""}
	if strings.Contains(guest.page(g0), "Déplacer vers") {
		t.Error("formulaire proposé à un invité")
	}
	if rec := move(guest, g0+"/deplacer", "vacances"); rec.Code == 303 || rec.Code == 200 {
		t.Errorf("invité : %d", rec.Code)
	}
	if _, err := srv.st.Bill("maison", b5.ID); err != nil {
		t.Error("l'invité a déplacé une dépense")
	}

	// Projet qui interdit la suppression : pas de déplacement non plus.
	p, _ := srv.st.Project("maison")
	p.DeletionDisabled = true
	srv.st.SaveProject(&p, false)
	if rec := move(alice, billPath(b5)+"/deplacer", "vacances"); rec.Code != 403 {
		t.Errorf("suppression désactivée : %d", rec.Code)
	}
}

// Nouvelle dépense : le formulaire porte, par libellé, la catégorie et les personnes de la dernière fois.
func TestBillFormHints(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	mk := func(what string, cat, ts int64, owers ...int64) {
		b := Bill{ProjectID: "maison", What: what, Amount: 5, Timestamp: ts, PayerID: ms[0].ID, CategoryID: cat, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
		if err := srv.st.SaveBill(&b, owers); err != nil {
			t.Fatal(err)
		}
	}
	if h, err := srv.st.Hints("maison"); err != nil || h != "" {
		t.Fatalf("projet vide : %q, %v", h, err)
	}
	mk("Pain", 3, 100, ms[0].ID, ms[1].ID)
	mk(" pain ", 7, 200, ms[1].ID) // la plus récente l'emporte, sans casse ni espaces
	mk("Virement", categoryReimburse, 300, ms[1].ID)
	mk("Resto ("+ms[0].Name+")", 4, 50, ms[0].ID)                    // part d'une dépense découpée : compte pour « Resto »
	mk(strings.Repeat("x", 58)+" ("+ms[0].Name+")", 6, 30, ms[0].ID) // 58 caractères sans le nom : gardé
	mk(strings.Repeat("y", 61), 6, 20, ms[0].ID)                     // trop long : écarté
	mk("Resto (midi)", 5, 40, ms[0].ID)                              // parenthèse qui n'est pas un nom : libellé à part
	h, err := srv.st.Hints("maison")
	want := `[["pain",7],["resto",4],["resto (midi)",5],["` + strings.Repeat("x", 58) + `",6]]`
	if err != nil || h != want {
		t.Fatalf("Hints = %s, %v ; attendu %s", h, err, want)
	}
	page := alice.do("GET", "/p/maison/ajouter", nil).Body.String()
	for _, w := range []string{`data-hints="[[&#34;pain&#34;,7],`, `src="/static/suggere.js?v=`, `id="what-hint"`} {
		if !strings.Contains(page, w) {
			t.Errorf("la page de création ne contient pas %s", w)
		}
	}
	bills, _ := srv.st.Bills("maison", BillFilter{})
	if edit := alice.do("GET", "/p/maison/d/"+itoa(bills[0].ID), nil).Body.String(); strings.Contains(edit, "data-hints") {
		t.Error("la modification d'une dépense ne devine rien")
	}
}

func TestArchiveAndLabelsFromSettings(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	if loc := alice.post("/p/maison/archiver", url.Values{"on": {"1"}}); loc != "/p/maison/reglages/projet?ok=archived" {
		t.Fatalf("archiver : %s", loc)
	}
	if p, _ := srv.st.Project("maison"); p.ArchivedTs == nil {
		t.Fatal("le projet n'est pas archivé")
	}
	if page := alice.do("GET", "/p/maison/reglages/projet", nil).Body.String(); !strings.Contains(page, "Sortir le projet des archives") {
		t.Error("la page ne propose pas de sortir des archives")
	}
	alice.post("/p/maison/archiver", nil)
	if p, _ := srv.st.Project("maison"); p.ArchivedTs != nil {
		t.Fatal("le projet est resté archivé")
	}

	for seg, table := range labelSegments {
		before, _ := srv.st.Labels("maison", table, "m")
		if loc := alice.post("/p/maison/"+seg, url.Values{"id": {"0"}, "name": {"Essai"}, "icon": {"🧪"}}); !strings.HasSuffix(loc, "/reglages/listes?ok=label-added#liste-"+seg) {
			t.Fatalf("%s, ajout : %s", seg, loc)
		}
		// L'ancre d'avant mène toujours quelque part : sur le menu, et sur la page de la liste.
		wants(t, alice.page("/p/maison/reglages"), `id="liste-`+seg+`"`)
		wants(t, alice.page("/p/maison/reglages/listes"), `id="liste-`+seg+`"`)
		after, _ := srv.st.Labels("maison", table, "m")
		if len(after) != len(before)+1 {
			t.Fatalf("%s : %d lignes après l'ajout, %d avant", seg, len(after), len(before))
		}
		id := after[len(after)-1].ID
		if rec := alice.do("POST", "/p/maison/"+seg, url.Values{"id": {"0"}, "name": {"Essai"}}); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s, doublon : %d", seg, rec.Code)
		}
		alice.post("/p/maison/"+seg, url.Values{"id": {itoa(id)}, "name": {"Essai 2"}, "icon": {""}})
		if l, _ := srv.st.Labels("maison", table, "m"); *l[len(l)-1].Name != "Essai 2" {
			t.Errorf("%s : pas renommé", seg)
		}
		// Une dépense qui porte la ligne supprimée repasse à « aucun ».
		b := Bill{ProjectID: "maison", What: "Truc", Amount: 5, Timestamp: 100, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
		if table == "categories" {
			b.CategoryID = id
		} else {
			b.PaymentModeID = id
		}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
		if table == "categories" {
			alice.post("/p/maison/budgets", url.Values{"budget-" + itoa(id): {"50"}})
			if bs, _ := srv.st.Budgets("maison"); len(bs) != 1 {
				t.Fatalf("plafond non posé : %v", bs)
			}
		}
		// Depuis un autre projet, la ligne n'existe pas.
		alice.post("/projets", url.Values{"name": {"Autre " + seg}})
		if rec := alice.do("POST", "/p/autre-"+seg+"/"+seg+"/"+itoa(id)+"/supprimer", nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s, suppression depuis un autre projet : %d", seg, rec.Code)
		}
		if loc := alice.post("/p/maison/"+seg+"/"+itoa(id)+"/supprimer", nil); !strings.HasSuffix(loc, "/reglages/listes?ok=label-removed#liste-"+seg) {
			t.Fatalf("%s, suppression : %s", seg, loc)
		}
		got, _ := srv.st.Bill("maison", b.ID)
		if got.CategoryID != 0 || got.PaymentModeID != 0 || got.LastChanged == 1 {
			t.Errorf("%s : dépense non remise à zéro : %+v", seg, got)
		}
		if bs, _ := srv.st.Budgets("maison"); len(bs) != 0 {
			t.Errorf("%s : le plafond de la catégorie supprimée est resté : %v", seg, bs)
		}
		if rec := alice.do("POST", "/p/maison/"+seg+"/"+itoa(id)+"/supprimer", nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s, suppression d'une ligne absente : %d", seg, rec.Code)
		}
	}
}

// Par articles : chaque article partagé entre ses preneurs, une dépense par personne, le total au centime.
func TestItemsSplit(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	base := "/p/maison"
	all := []string{itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)}
	v := url.Values{"amount": {"12"}, "what": {"Ticket"}, "payer": {all[0]}, "date": {"2026-12-10"}, "split": {"articles"}, "comment": {"marché"},
		"art-1": {"Vin"}, "artp-1": {"10"}, "artm-1": all, "artp-2": {"2,50"}, "artm-2": {all[2]}, "part-" + all[0]: {"99"}}
	refused := func(why, message string) {
		t.Helper()
		rec := alice.do("POST", base+"/ajouter", v)
		if rec.Code != 422 || !strings.Contains(html.UnescapeString(rec.Body.String()), message) {
			t.Errorf("%s : code %d, message attendu %q", why, rec.Code, message)
		}
	}
	refused("montant différent du total", "Les articles font 12,50\u00a0€, pas 12,00\u00a0€.")
	v.Set("amount", "12,50")
	v.Del("artm-2")
	refused("article sans preneur", "Coche qui prend l’article 2.")
	// Le formulaire refusé garde les cases décochées.
	if body := alice.do("POST", base+"/ajouter", v).Body.String(); strings.Count(body, `name="artm-2"`) != 3 || strings.Contains(body, `name="artm-2" value="`+all[2]+`" checked`) {
		t.Error("les cases de l'article 2 ne sont pas rendues décochées")
	}
	v.Set("artm-2", all[2])
	v.Set("artp-1", "abc")
	refused("prix illisible", "Le prix de l’article 1 n’est pas lisible.")
	v.Set("artp-1", "10")
	// Un nom sans prix est une ligne oubliée, pas une ligne vide ; la première ligne fautive est signalée, son prix a le focus.
	v.Set("art-3", "Pain")
	v.Set("art-4", "Sel")
	refused("nom sans prix", "Le prix de l’article 3 n’est pas lisible.")
	if body := alice.do("POST", base+"/ajouter", v).Body.String(); !strings.Contains(body, `name="artp-3"`) || strings.Count(body, " autofocus") != 1 {
		t.Error("le focus n'est pas sur le prix de l'article 3, et lui seul")
	}
	v.Del("art-3")
	v.Del("art-4")
	// Un prix peut être un calcul ; quelqu'un qui n'est pas dans le partage n'est pas oublié sans le dire.
	v.Set("artp-2", "1,25*2")
	v.Add("artm-2", "999999")
	refused("preneur inconnu", "n’est plus dans le partage")
	v.Set("artm-2", all[2])
	if len(allBills(t, srv, "maison")) != 0 {
		t.Fatal("un ticket refusé a enregistré une dépense")
	}
	alice.post(base+"/ajouter", v)
	got, total := map[string]string{}, 0.0
	for _, b := range allBills(t, srv, "maison") {
		got[b.What] = money(b.Amount) + " " + b.Comment
		total += b.Amount
	}
	// Les membres sont lus par nom : alice, Yann, Zoé. Le centime de reste va à la première.
	want := map[string]string{"Ticket (alice)": "3,34\u00a0€ marché\nVin 3,34", "Ticket (Yann)": "5,83\u00a0€ marché\nVin 3,33", "Ticket (Zoé)": "3,33\u00a0€ marché\nVin 3,33"}
	if len(got) != len(want) || math.Abs(total-12.5) > 1e-9 {
		t.Fatalf("dépenses du ticket : %v, total %v", got, total)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s : %q au lieu de %q", k, got[k], w)
		}
	}
}

func TestMonthlyCost(t *testing.T) {
	for _, c := range []struct {
		repeat string
		freq   int64
		want   float64
	}{
		{"m", 1, 100}, {"m", 3, 100.0 / 3}, {"y", 1, 100.0 / 12}, {"y", 2, 100.0 / 24}, {"w", 1, 100 * 365.25 / 12 / 7},
		{"w", 2, 100 * 365.25 / 12 / 14}, {"d", 1, 100 * 365.25 / 12}, {"d", 3, 100 * 365.25 / 36}, {"b", 5, 100 * 365.25 / 12 / 14}, {"s", 5, 200}, {"n", 1, 0}, {"m", 0, 100},
	} {
		if got := monthlyCost(Bill{Amount: 100, Repeat: c.repeat, RepeatFreq: c.freq}); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s pas %d : %v, attendu %v", c.repeat, c.freq, got, c.want)
		}
	}
}

func TestRepeatsPage(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	if p := alice.page("/p/maison/repetees"); !strings.Contains(p, "Aucune dépense répétée") {
		t.Fatalf("état vide absent : %s", p)
	}
	ts := time.Now().AddDate(0, 0, -10).Unix()
	mk := func(what string, until *string, deleted int64) {
		b := Bill{ProjectID: "maison", What: what, Amount: 600, Timestamp: ts, PayerID: ms[1].ID, CategoryID: 0, PaymentMode: "n",
			Repeat: "m", RepeatFreq: 1, RepeatUntil: until, Deleted: deleted, LastChanged: 1}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	past := "2000-01-01"
	mk("Loyer", nil, 0)
	mk("Finie", &past, 0)
	mk("Corbeille", nil, 1)
	refund := Bill{ProjectID: "maison", What: "Virement", Amount: 50, Timestamp: ts, PayerID: ms[1].ID, CategoryID: categoryReimburse,
		PaymentMode: "n", Repeat: "m", RepeatFreq: 3, LastChanged: 1}
	if err := srv.st.SaveBill(&refund, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	p := alice.page("/p/maison/repetees")
	// Un remboursement répété se voit, pour pouvoir l'arrêter, mais ne compte pas dans le total.
	wants(t, p, "Virement", "Tous les 3 mois", "Total estimé par mois : "+money(600))
	if !strings.Contains(p, "Loyer") || !strings.Contains(p, "Zoé") || !strings.Contains(p, "600,00") || strings.Contains(p, "Finie") || strings.Contains(p, "Corbeille</a>") {
		t.Errorf("liste inattendue : %s", p)
	}
	srv.demo = true
	if p := alice.page("/p/maison/repetees"); !strings.Contains(p, "arrêtées") || strings.Contains(p, "Prochaine date") {
		t.Errorf("démo : %s", p)
	}
}

// #64 : même montant à un demi-centime, date à un jour près, hors corbeille et hors remboursements ; un simple avis en texte.
func TestSimilarBills(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	ms, _ := srv.st.Members("maison", 0)
	day := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	save := func(what string, amount float64, d time.Time, cat, deleted int64) {
		t.Helper()
		b := Bill{ProjectID: "maison", What: what, Amount: amount, Timestamp: d.Unix(), PayerID: ms[0].ID, CategoryID: cat, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, Deleted: deleted}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	save("Pain", 12.5, day, 0, 0)
	save("Corbeille", 7, day, 0, 1)
	save("Remb", 8, day, categoryReimburse, 0)
	save("Loin", 9, day.AddDate(0, 0, -2), 0, 0)
	check := func(amount, date string) string {
		t.Helper()
		rec := alice.do("GET", "/p/maison/doublon?"+url.Values{"amount": {amount}, "date": {date}}.Encode(), nil)
		if rec.Code == 204 {
			return ""
		}
		return rec.Body.String()
	}
	for _, c := range []struct{ amount, date, want string }{
		{"12,50", "2026-12-10", "Pain"}, {"10+2,5", "2026-12-11", "Pain"}, {"12.5", "2026-12-09", "Pain"},
		{"12,50", "2026-12-12", ""}, {"12,51", "2026-12-10", ""}, {"7", "2026-12-10", ""}, {"8", "2026-12-10", ""}, {"9", "2026-12-10", ""},
		{"9", "2026-12-11", ""}, {"9", "2026-12-09", "Loin"}, {"x", "2026-12-10", ""}, {"12,50", "pas une date", ""},
	} {
		got := check(c.amount, c.date)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s le %s : %q, attendu %q", c.amount, c.date, got, c.want)
		}
	}
	if got := check("12,50", "2026-12-10"); !strings.Contains(got, "payée par alice") || !strings.Contains(got, "12,50\u00a0€") {
		t.Errorf("la phrase ne nomme pas le payeur et le montant : %q", got)
	}
}

// #64 : une saisie découpée (articles, montants, pourcentages, parts perso) retient son total ; le retaper prévient, une seule fois.
func TestSimilarTicketTotal(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, b, c := itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)
	add := func(what string, v url.Values) {
		t.Helper()
		v.Set("what", what)
		v.Set("payer", a)
		v.Set("date", "2026-12-10")
		if rec := alice.do("POST", "/p/maison/ajouter", v); rec.Code >= 400 {
			t.Fatalf("%s : code %d", what, rec.Code)
		}
	}
	add("Articles", url.Values{"amount": {"12,50"}, "split": {"articles"}, "artp-1": {"10"}, "artm-1": {a, b}, "artp-2": {"2,50"}, "artm-2": {c}})
	add("Montants", url.Values{"amount": {"20"}, "split": {"montants"}, "part-" + a: {"5"}, "part-" + b: {"15"}})
	add("Pourcentages", url.Values{"amount": {"30"}, "split": {"pct"}, "part-" + a: {"50"}, "part-" + b: {"50"}})
	add("Perso", url.Values{"amount": {"40"}, "split": {"perso"}, "part-" + a: {"3"}, "for": {b, c}})
	add("Une seule part", url.Values{"amount": {"50"}, "split": {"montants"}, "part-" + a: {"50"}})
	check := func(amount string) string {
		t.Helper()
		rec := alice.do("GET", "/p/maison/doublon?"+url.Values{"amount": {amount}, "date": {"2026-12-10"}}.Encode(), nil)
		return rec.Body.String()
	}
	for what, amount := range map[string]string{"Articles": "12,50", "Montants": "20", "Pourcentages": "30", "Perso": "40"} {
		got := check(amount)
		if !strings.Contains(got, "Un ticket de "+money(map[string]float64{"12,50": 12.5, "20": 20, "30": 30, "40": 40}[amount])) || !strings.Contains(got, what) || strings.Count(got, "«") != 1 {
			t.Errorf("%s : %q", what, got)
		}
	}
	if got := check("50"); strings.Contains(got, "ticket") || !strings.Contains(got, "Une seule part") {
		t.Errorf("une seule dépense : %q", got)
	}
	// Mise à la corbeille de toutes les parts : plus d'avis.
	bills, _ := srv.st.Bills("maison", BillFilter{})
	for _, bl := range bills {
		if strings.HasPrefix(bl.What, "Montants") {
			bl.Deleted = 1
			srv.st.SaveBill(&bl, nil)
		}
	}
	if got := check("20"); got != "" {
		t.Errorf("parts à la corbeille : %q", got)
	}
}

// Des parts écrites avec trois décimales ne font pas des dépenses au demi-centime : la saisie est refusée (ou arrondie), jamais gardée telle quelle.
func TestSplitPartsAreWholeCents(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, b, c := itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)
	form := url.Values{"amount": {"10"}, "what": {"Pizza"}, "payer": {a}, "date": {"2026-12-09"}, "split": {"montants"},
		"part-" + a: {"3,333"}, "part-" + b: {"3,333"}, "part-" + c: {"3,334"}}
	if rec := alice.do("POST", "/p/maison/ajouter", form); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("attendu un refus, reçu %d", rec.Code)
	}
	// Arrondies au centime, ces parts font 3,33 + 3,33 + 3,33 : refusé, rien n'est écrit.
	if got := allBills(t, srv, "maison"); len(got) != 0 {
		t.Fatalf("%d dépenses écrites", len(got))
	}
	// Ici les parts arrondies tombent juste : 3,33 + 3,33 = 6,66.
	form.Set("amount", "6,66")
	form.Set("part-"+a, "3,331")
	form.Set("part-"+b, "3,329")
	form.Del("part-" + c)
	if rec := alice.do("POST", "/p/maison/ajouter", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("saisie arrondie refusée : %d", rec.Code)
	}
	for _, bill := range allBills(t, srv, "maison") {
		if math.Abs(bill.Amount*100-math.Round(bill.Amount*100)) > 1e-9 {
			t.Errorf("%s : %v n'est pas au centime", bill.What, bill.Amount)
		}
	}
}

// Des montants saisis sans changer la répartition : refusé, sinon la dépense part à parts égales sans le dire.
func TestAmountsWithoutSplitAreRefused(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, b := itoa(ms[0].ID), itoa(ms[1].ID)
	form := url.Values{"amount": {"100"}, "what": {"Gîte"}, "payer": {a}, "for": {a, b}, "date": {"2026-12-10"}, "split": {"parts"},
		"part-" + a: {"90"}, "part-" + b: {"10"}}
	rec := alice.do("POST", "/p/maison/ajouter", form)
	if rec.Code != http.StatusUnprocessableEntity || len(allBills(t, srv, "maison")) != 0 {
		t.Fatalf("code %d, %d dépenses", rec.Code, len(allBills(t, srv, "maison")))
	}
	wants(t, rec.Body.String(), "choisis aussi la répartition", `value="90"`)
	form.Set("split", "montants")
	alice.post("/p/maison/ajouter", form)
	if n := len(allBills(t, srv, "maison")); n != 2 {
		t.Fatalf("%d dépenses", n)
	}
}

// Ce qu'on vient de faire se voit : le lien d'invité créé est déplié, la corbeille est à un clic, l'invité sait qui il est.
func TestFirstStepsAreVisible(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	if err := srv.st.NewLink("maison", "Bob", levelParticipant, &ms[1].ID); err != nil {
		t.Fatal(err)
	}
	open := `<details class="more" open>
    <summary><span class="two">` + ms[1].Name
	wants(t, alice.do("GET", "/p/maison/reglages/acces?ok=link-added", nil).Body.String(), open)
	if strings.Contains(alice.do("GET", "/p/maison/reglages/acces", nil).Body.String(), open) {
		t.Error("lien déplié sans raison")
	}
	wants(t, alice.do("GET", "/p/maison?ok=trashed", nil).Body.String(), `<a href="/p/maison/corbeille">Voir la corbeille</a>`)
	links, _ := srv.st.Links("maison")
	wants(t, alice.do("GET", "/i/"+links[0].Token, nil).Body.String(), "Tu es "+ms[1].Name+".")
	if strings.Contains(alice.do("GET", "/p/maison", nil).Body.String(), "Tu es "+ms[0].Name+".") {
		t.Error("la phrase n'est utile qu'à un invité")
	}
}
