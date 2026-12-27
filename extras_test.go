package main

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Toute phrase passée à T dans les gabarits et le code a sa traduction anglaise.
func TestEnglishCoverage(t *testing.T) {
	files, _ := filepath.Glob("templates/*.html")
	files = append(files, "web.go", "web_extras.go", "web_petites.go", "actual.go")
	re := regexp.MustCompile(`\.Tf? ?\(?"((?:[^"\\]|\\.)*)"`)
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			if _, ok := en[m[1]]; !ok && m[1] != "" {
				t.Errorf("%s : pas de traduction anglaise pour %q", f, m[1])
			}
		}
	}
	for _, list := range [][]option{repeats} {
		for _, o := range list {
			if _, ok := en[o.Label]; !ok {
				t.Errorf("pas de traduction pour %q", o.Label)
			}
		}
	}
	for _, a := range actions {
		if _, ok := en[a[0]]; !ok {
			t.Errorf("pas de traduction pour %q", a[0])
		}
	}
}

func TestNextRepeat(t *testing.T) {
	at := func(s string) int64 {
		d, _ := time.ParseInLocation("2006-01-02", s, time.Local)
		return d.Add(12 * time.Hour).Unix()
	}
	for _, c := range []struct{ repeat, from, want string }{
		{"d", "2026-12-31", "2027-01-01"}, {"w", "2026-12-10", "2026-12-17"}, {"b", "2026-12-10", "2026-12-24"},
		{"s", "2026-12-03", "2026-12-15"}, {"s", "2026-12-15", "2027-01-01"}, {"m", "2026-01-31", "2026-02-28"},
		{"m", "2026-12-10", "2027-01-10"}, {"y", "2024-02-29", "2025-02-28"},
	} {
		next, ok := nextRepeat(Bill{Repeat: c.repeat, RepeatFreq: 1, Timestamp: at(c.from)})
		if got := next.Format("2006-01-02"); !ok || got != c.want {
			t.Errorf("%s depuis %s : %s, attendu %s", c.repeat, c.from, got, c.want)
		}
	}
	if _, ok := nextRepeat(Bill{Repeat: "n"}); ok {
		t.Error("une dépense sans répétition ne se répète pas")
	}
}

func TestExtras(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local).Unix()
	srv.now = func() int64 { return now }
	h := srv.routes()
	alice, bob := browser{t, h, "alice"}, browser{t, h, "bob"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	wants(t, alice.page("/projets"), `href="/p/maison"`, "Maison")
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	members, _ := srv.st.Members("maison", 0)
	ids := map[string]string{}
	for _, m := range members {
		ids[m.Name] = itoa(m.ID)
	}
	both := []string{ids["alice"], ids["Zoé"]}
	// Un loyer mensuel saisi il y a trois mois : trois occurrences à rattraper.
	// La date se saisit sans déplier « Plus de détails ».
	if form := alice.page(base + "/ajouter"); strings.Index(form, `id="date"`) > strings.Index(form, `<details class="more"`) {
		t.Error("la date est dans le repli")
	}
	alice.post(base+"/ajouter", url.Values{"amount": {"900"}, "what": {"Loyer"}, "payer": {ids["alice"]}, "for": both, "date": {"2026-09-05"}, "repeat": {"m"}})
	// Une répétition avec date de fin, à la création (plantait) : une seule occurrence avant la fin.
	alice.post(base+"/ajouter", url.Values{"amount": {"5"}, "what": {"Abonnement"}, "payer": {ids["alice"]}, "for": both, "date": {"2026-10-20"}, "repeat": {"m"}, "until": {"2026-11-30"}})
	alice.post(base+"/ajouter", url.Values{"amount": {"40"}, "what": {"Courses"}, "payer": {ids["Zoé"]}, "for": both, "date": {"2026-12-01"}, "cat": {"1"}})
	if err := srv.runRepeats(); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	rents, _ := srv.st.Bills("maison", BillFilter{Deleted: &zero, Search: "Loyer"})
	if len(rents) != 4 || rents[3].Repeat != "m" || rents[0].Repeat != "n" || len(rents[3].OwerIDs) != 2 {
		t.Fatalf("loyers après rattrapage : %d", len(rents))
	}
	if err := srv.runRepeats(); err != nil || func() int64 { n, _ := srv.st.CountBills("maison", BillFilter{Deleted: &zero}); return n }() != 7 {
		t.Error("un second passage ne doit rien créer")
	}

	// Filtres, statistiques (12 derniers mois par défaut), export, journal.
	if body := alice.page(base + "?payer=" + ids["Zoé"]); strings.Contains(body, "Loyer") || !strings.Contains(body, "Courses") {
		t.Error("le filtre par payeur ne filtre pas")
	}
	wants(t, alice.page(base+"/stats"), "3 650,00 €", "Courses", "décembre 2026", "Sans catégorie")
	wants(t, alice.page(base+"/stats?periode=dates&du=2026-12-01&au=2026-12-01"), "40,00 €")
	csv := alice.page(base + "/export.csv")
	wants(t, csv, "Date,Libellé,Montant", "2026-09-05,Loyer,900.00,alice,\"alice, Zoé\"")
	if csvCell("=1+1") != "'=1+1" {
		t.Error("une formule dans une cellule n'est pas désamorcée")
	}
	wants(t, alice.page(base+"/journal"), "a ajouté", "Loyer, 900,00 €", "a répété", "Ardoise")

	// Corbeille : supprimer, restaurer, supprimer pour de bon.
	edit := base + "/d/" + itoa(rents[0].ID)
	alice.post(edit+"/supprimer", nil)
	wants(t, alice.page(base+"/corbeille"), "Loyer", "Restaurer")
	alice.post(base+"/corbeille/"+itoa(rents[0].ID)+"/restaurer", nil)
	wants(t, alice.page(edit), "Modifier la dépense")
	alice.post(edit+"/supprimer", nil)
	alice.post(base+"/corbeille/vider", nil)
	wants(t, alice.page(base+"/corbeille"), "La corbeille est vide")

	// Partage avec un compte : rien, puis lecture, puis retrait.
	if rec := bob.do("GET", "/projets", nil); rec.Code != 200 {
		t.Fatal("bob doit pouvoir ouvrir sa liste")
	}
	alice.post(base+"/partages", url.Values{"user": {"bob"}, "level": {"1"}})
	wants(t, bob.page(base), "Courses")
	if rec := bob.do("POST", base+"/partages", url.Values{"user": {"bob"}, "level": {"4"}}); rec.Code != 403 {
		t.Errorf("un lecteur se donne les droits : code %d", rec.Code)
	}
	alice.post(base+"/partages", url.Values{"user": {"bob"}, "level": {"0"}})
	if rec := bob.do("GET", base, nil); rec.Code != 404 {
		t.Errorf("partage retiré : code %d", rec.Code)
	}

	// Une dépense datée dans le futur compte dans « tout le projet », pas dans les 12 derniers mois.
	alice.post(base+"/ajouter", url.Values{"amount": {"1000"}, "what": {"Acompte"}, "payer": {ids["alice"]}, "for": both, "date": {"2027-03-01"}})
	wants(t, alice.page(base+"/stats?periode=tout&vue=depenses"), "01/03/2027")
	if strings.Contains(alice.page(base+"/stats?vue=depenses"), "01/03/2027") {
		t.Error("une dépense future compte dans les 12 derniers mois")
	}
	// Bilan d'une année (#28) : une année passée se choisit, avec ses plus grosses dépenses ; l'année en cours
	// rappelle la même période un an plus tôt, au total et par catégorie.
	alice.post(base+"/ajouter", url.Values{"amount": {"500"}, "what": {"Vacances"}, "payer": {ids["alice"]}, "for": both, "date": {"2025-06-10"}})
	wants(t, alice.page(base+"/stats"), `value="2025"`, "Année 2025")
	wants(t, alice.page(base+"/stats?periode=2025&vue=depenses"), "500,00", "Vacances", "10/06/2025", "Même période en 2024", `value="2025" selected`)
	wants(t, alice.page(base+"/stats?periode=annee"), "Même période en 2025", "500,00", "de plus", "€ en 2025")
	if body := alice.page(base + "/stats?periode=2031"); !strings.Contains(body, "Les 12 derniers mois") {
		t.Error("une année future doit retomber sur les 12 derniers mois")
	}
	// Un lien importé de Cospend avec mot de passe ne s'ouvre pas sur le web.
	if _, err := srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level, password) VALUES('maison','l','motdepasse0000000000000000000000',2,'secret')`); err != nil {
		t.Fatal(err)
	}
	if rec := (browser{t, h, ""}).do("GET", "/i/motdepasse0000000000000000000000", nil); rec.Code != 404 {
		t.Errorf("lien à mot de passe ouvert sans mot de passe : code %d", rec.Code)
	}
	srv.st.db.Exec(`DELETE FROM shares WHERE password='secret'`)
	// Retirer un lien ne retire pas le partage d'un compte.
	alice.post(base+"/partages", url.Values{"user": {"bob"}, "level": {"1"}})
	shares, _ := srv.st.Shares("maison")
	alice.post(base+"/liens/"+itoa(shares[0].ID)+"/supprimer", nil)
	if rec := bob.do("GET", base, nil); rec.Code != 200 {
		t.Errorf("la route des liens a retiré un partage de compte : code %d", rec.Code)
	}
	alice.post(base+"/partages", url.Values{"user": {"bob"}, "level": {"0"}})

	// Lien d'invité rattaché à Zoé : elle voit son solde, saisit, mais ne touche pas aux réglages.
	alice.post(base+"/liens", url.Values{"member": {ids["Zoé"]}, "level": {"2"}})
	links, _ := srv.st.Links("maison")
	if len(links) != 1 || len(links[0].Token) != 32 {
		t.Fatalf("liens : %v", links)
	}
	wants(t, alice.page(base+"/reglages/acces"), "https://ardoise.example/i/"+links[0].Token)
	guest := browser{t, h, ""}
	g := "/i/" + links[0].Token
	body := guest.page(g)
	wants(t, body, "Tu dois", "Tu as payé", `href="`+g+`/ajouter"`)
	if strings.Contains(body, "/projets") {
		t.Error("la page d'un invité mène à la liste des projets")
	}
	guest.post(g+"/ajouter", url.Values{"amount": {"10"}, "what": {"Pain"}, "payer": {ids["Zoé"]}, "for": both, "date": {"2026-12-10"}})
	wants(t, alice.page(base+"/journal"), "Zoé (invité)", "Pain")
	if rec := guest.do("POST", g+"/membres", url.Values{"id": {"0"}, "name": {"X"}}); rec.Code != 404 && rec.Code != 405 {
		t.Errorf("un invité gère les personnes : code %d", rec.Code)
	}
	if rec := guest.do("GET", "/i/"+strings.Repeat("0", 32), nil); rec.Code != 404 {
		t.Errorf("lien inconnu : code %d", rec.Code)
	}
	// Le même lien sert MoneyBuster comme projet d'invité.
	if code, data := (client{t: t, h: h}).call("GET", ocsBase+"/public/projects/"+links[0].Token+"/no-pass", nil); code != 200 || data.(map[string]any)["name"] != "Maison" {
		t.Errorf("lien d'invité par l'API : code %d", code)
	}
	alice.post(base+"/liens/"+itoa(links[0].ID)+"/supprimer", nil)
	if rec := guest.do("GET", g, nil); rec.Code != 404 {
		t.Errorf("lien retiré : code %d", rec.Code)
	}

	// Compte : un mot de passe d'appli créé sur le web ouvre l'API, puis se retire.
	rec := alice.do("POST", "/compte/mots-de-passe", url.Values{"label": {"Téléphone"}})
	token := regexp.MustCompile(`value="([0-9a-f]{32})"`).FindStringSubmatch(rec.Body.String())
	if token == nil || !srv.st.CheckAppPassword("alice", token[1]) {
		t.Fatal("mot de passe d'appli non affiché ou refusé")
	}
	pws, _ := srv.st.AppPasswords("alice")
	alice.post("/compte/mots-de-passe/"+itoa(pws[len(pws)-1].ID)+"/supprimer", nil)
	if srv.st.CheckAppPassword("alice", token[1]) {
		t.Error("mot de passe retiré encore accepté")
	}

	// Anglais : par le navigateur, puis par le choix enregistré.
	if body := alice.do("GET", base, nil, "Accept-Language", "en-GB,en;q=0.9").Body.String(); !strings.Contains(body, "Add an expense") {
		t.Error("page non traduite pour un navigateur anglais")
	}
	if ck := alice.do("POST", base+"/langue", url.Values{"lang": {"en"}}).Header().Get("Set-Cookie"); !strings.HasPrefix(ck, "lang=en") {
		t.Errorf("choix de langue : %q", ck)
	}
}
