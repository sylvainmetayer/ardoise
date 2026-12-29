package main

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestServiceWorkerServed(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	// Sans identité : le navigateur relit le script sans passer par le web, et il ne contient rien de privé.
	rec := browser{t, h, ""}.do("GET", "/sw.js", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /sw.js : %d", rec.Code)
	}
	for k, want := range map[string]string{"Content-Type": "text/javascript; charset=utf-8", "Cache-Control": "no-cache", "Service-Worker-Allowed": "/", "X-Content-Type-Options": "nosniff"} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s : %q, attendu %q", k, got, want)
		}
	}
	body := rec.Body.String()
	wants(t, body, "const VERSION = \"", `"/static/app.css?v=`, `"/static/horsligne.js?v=`, `"/static/fonts/rethinksans.woff2"`, "ardoise-static-")
	// Même contenu, même version ; un autre contenu de static/ ou de sw.js changerait l'empreinte.
	if again := (browser{t, h, ""}).do("GET", "/sw.js", nil).Body.String(); again != body {
		t.Error("la version change d'une requête à l'autre")
	}
	old := swSource
	defer func() { swSource = old }()
	swSource += "\n// autre version\n"
	if _, other := staticHash(); strings.Contains(body, other) {
		t.Error("la version ne suit pas le contenu")
	}
	// Styles et scripts portent l'empreinte, et se gardent alors un an ; sans elle ou avec une autre, une heure.
	_, ver := staticIndex()
	for q, want := range map[string]string{"?v=" + ver: "public, max-age=31536000, immutable", "?v=ancienne": "public, max-age=3600", "": "public, max-age=3600"} {
		if got := (browser{t, h, ""}).do("GET", "/static/app.css"+q, nil).Header().Get("Cache-Control"); got != want {
			t.Errorf("cache de app.css%s : %q", q, got)
		}
	}
	// Les routes de l'API ne sont pas touchées : /sw.js n'existe qu'en GET.
	if code, _ := raw(h, "POST", "/sw.js", url.Values{}, "", ""); code != 405 {
		t.Errorf("POST /sw.js : %d", code)
	}
}

func TestOfflinePagesAndGuests(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	// Un compte : l'identité, le script, les textes traduits et le champ d'idempotence.
	form := alice.page(base + "/ajouter")
	wants(t, form, `<meta name="ardoise-user" content="alice">`, `src="/static/horsligne.js?v=`, `id="hl-texts"`, `id="hl-login"`,
		`name="idem"`, ` data-queue`, "Dépense enregistrée sur cet appareil")
	if m := regexpIdem.FindStringSubmatch(form); m == nil || !validIdem(m[1]) {
		t.Errorf("champ idem absent ou illisible : %v", m)
	}
	wants(t, alice.page("/projets"), `name="ardoise-user"`)
	if body := alice.do("GET", base+"/ajouter", nil, "Accept-Language", "en").Body.String(); !strings.Contains(body, "Expense saved on this device") || strings.Contains(body, "enregistrée sur cet appareil") {
		t.Error("textes hors ligne non traduits")
	}
	// La page de la file ne porte aucune donnée de projet, et exige une identité.
	off := alice.page("/hors-ligne")
	wants(t, off, `id="hl-list"`, "Hors ligne")
	if strings.Contains(off, "Maison") {
		t.Error("la page hors ligne nomme un projet")
	}
	if rec := (browser{t, h, ""}).do("GET", "/hors-ligne", nil); rec.Code != 401 || strings.Contains(rec.Body.String(), "ardoise-user") {
		t.Errorf("/hors-ligne sans identité : %d", rec.Code)
	}
	// Modifier une dépense : pas de champ d'idempotence, pas d'interception.
	alice.post(base+"/ajouter", url.Values{"amount": {"5"}, "what": {"Pain"}, "payer": {id}, "for": {id}, "date": {"2026-12-10"}})
	bills, _ := srv.st.Bills("maison", BillFilter{})
	edit := alice.page(base + "/d/" + itoa(bills[0].ID))
	if strings.Contains(edit, `name="idem"`) || strings.Contains(edit, "data-queue") {
		t.Error("le formulaire de modification porte l'idempotence")
	}
	// Un invité : ni service worker, ni script, ni identité, ni file ; ses pages restent privées.
	alice.post(base+"/liens", url.Values{"member": {id}, "level": {"2"}})
	links, _ := srv.st.Links("maison")
	tok := links[0].Token
	guest := browser{t, h, ""}
	for _, p := range []string{"/i/" + tok, "/i/" + tok + "/soldes", "/i/" + tok + "/ajouter"} {
		body := guest.page(p)
		for _, no := range []string{"ardoise-user", "horsligne.js", "hl-texts", "hl-login", "data-queue", "serviceWorker"} {
			if strings.Contains(body, no) {
				t.Errorf("%s (invité) contient %q", p, no)
			}
		}
	}
	// Le formulaire d'un invité garde l'idempotence côté serveur, sans la file.
	wants(t, guest.page("/i/"+tok+"/ajouter"), `name="idem"`)
	// Le service worker ne couvre jamais les adresses d'invité, de l'API ni du compte.
	for _, p := range []string{"/i/" + tok, "/compte", "/ocs/v2.php/x", "/index.php/x", "/remote.php/x", "/status.php", "/p/maison/export.csv", "/p/maison/stats"} {
		if strings.Contains(swSource, `"`+p+`"`) {
			t.Errorf("sw.js nomme %s", p)
		}
	}
	for _, want := range []string{`/^\/p\/[^/]+(\/soldes|\/ajouter)?$/`, `"/projets"`, `"/hors-ligne"`} {
		if !strings.Contains(swSource, want) {
			t.Errorf("sw.js ne contient plus %s", want)
		}
	}
}

func TestIdempotentSave(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	count := func() int { b, _ := srv.st.Bills("maison", BillFilter{}); return len(b) }
	form := func(idem string) url.Values {
		return url.Values{"amount": {"12,50"}, "what": {"Courses"}, "payer": {id}, "for": {id}, "date": {"2026-12-10"}, "idem": {idem}}
	}
	key := "0123456789abcdef-0123"
	// Une saisie refusée ne réserve rien : sa version corrigée, avec le même identifiant, passe.
	bad := form(key)
	bad.Set("what", "")
	if rec := alice.do("POST", base+"/ajouter", bad); rec.Code != 422 || !strings.Contains(rec.Body.String(), `value="`+key+`"`) || !strings.Contains(rec.Body.String(), "data-posted") {
		t.Fatalf("saisie refusée : %d, l'identifiant doit revenir dans le formulaire", rec.Code)
	}
	if count() != 0 {
		t.Fatal("une saisie refusée a créé une dépense")
	}
	if loc := alice.post(base+"/ajouter", form(key)); loc != base+"?ok=added" || count() != 1 {
		t.Fatalf("première saisie : %q, %d dépenses", loc, count())
	}
	// La réponse s'est perdue : la même saisie rejouée répond comme un succès et ne crée rien.
	for i := 0; i < 2; i++ {
		if loc := alice.post(base+"/ajouter", form(key)); loc != base+"?ok=added" || count() != 1 {
			t.Fatalf("saisie rejouée : %q, %d dépenses", loc, count())
		}
	}
	// La file ajoute « as » : la même saisie reste un rejeu, mais elle est refusée sous la session d'une autre personne.
	as := form(key)
	as.Set("as", "alice")
	if loc := alice.post(base+"/ajouter", as); loc != base+"?ok=added" || count() != 1 {
		t.Errorf("rejeu par la file : %q, %d dépenses", loc, count())
	}
	as.Set("as", "bob")
	as.Set("what", "Autre")
	if rec := alice.do("POST", base+"/ajouter", as); rec.Code != 409 || count() != 1 {
		t.Errorf("saisie d'une autre personne : code %d, %d dépenses", rec.Code, count())
	}
	// Un autre identifiant crée une autre dépense ; un identifiant illisible n'empêche rien (ni ne protège).
	alice.post(base+"/ajouter", form("fedcba9876543210-9999"))
	alice.post(base+"/ajouter", form("pas un identifiant!"))
	alice.post(base+"/ajouter", form("pas un identifiant!"))
	if count() != 4 {
		t.Errorf("%d dépenses, attendu 4", count())
	}
	// Formulaire restauré par le navigateur (même identifiant) puis modifié : c'est une autre dépense, elle est créée.
	restored := form(key)
	restored.Set("what", "Pain")
	if loc := alice.post(base+"/ajouter", restored); loc != base+"?ok=added" || count() != 5 {
		t.Errorf("formulaire restauré et modifié : %q, %d dépenses, attendu 5", loc, count())
	}
	save := func(key, pid string, ts int64) error {
		_, err := srv.st.SaveBillsEach([]*Bill{{ProjectID: pid, What: "Relevé", Amount: 1, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: ts}},
			[]int64{ms[0].ID}, []string{key})
		return err
	}
	// Une réservation ne survit pas à une panne d'enregistrement : la personne peut réessayer.
	if save("aaaaaaaaaaaaaaaa", "absent", 5000) == nil {
		t.Fatal("dépense d'un projet absent : elle devait être refusée par la base")
	}
	if seen, _ := srv.st.IdemSeen("aaaaaaaaaaaaaaaa"); seen {
		t.Error("identifiant non rendu")
	}
	// Purge : une réservation plus vieille que idempotencyKeep disparaît à la réservation suivante.
	save("bbbbbbbbbbbbbbbb", "maison", 1)
	save("cccccccccccccccc", "maison", idempotencyKeep+100)
	if seen, _ := srv.st.IdemSeen("bbbbbbbbbbbbbbbb"); seen {
		t.Error("identifiant ancien non purgé")
	}
	if seen, _ := srv.st.IdemSeen("cccccccccccccccc"); !seen {
		t.Error("identifiant récent purgé")
	}
}

// La protection cross-origin reste en place : le fetch de la file est same-origin, un envoi d'un autre site est refusé.
func TestOfflineSendPassesCrossOriginProtection(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	ms, _ := srv.st.Members("maison", 0)
	id := itoa(ms[0].ID)
	form := url.Values{"amount": {"3"}, "what": {"Café"}, "payer": {id}, "for": {id}, "date": {"2026-12-10"}, "idem": {"1111111111111111"}}
	if rec := alice.do("POST", "/p/maison/ajouter", form, "Sec-Fetch-Site", "same-origin", "Origin", "http://example.com", "Host", "example.com"); rec.Code != 303 {
		t.Errorf("fetch same-origin : %d", rec.Code)
	}
	form.Set("idem", "2222222222222222")
	if rec := alice.do("POST", "/p/maison/ajouter", form, "Sec-Fetch-Site", "cross-site"); rec.Code != 403 {
		t.Errorf("envoi d'un autre site : %d", rec.Code)
	}
}

var regexpIdem = regexp.MustCompile(`name="idem" value="([^"]*)"`)

// Une répartition en plusieurs dépenses s'écrit en une transaction : si la dernière part échoue, rien n'est écrit,
// la clé est rendue et le rejeu crée bien les trois.
func TestSplitIsAtomic(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	for _, n := range []string{"Bruno", "Carole"} {
		alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {n}, "weight": {"1"}, "activated": {"1"}})
	}
	ms, _ := srv.st.Members("maison", 0)
	form := url.Values{"amount": {"30"}, "what": {"Billets"}, "payer": {itoa(ms[0].ID)}, "date": {"2026-12-10"},
		"split": {"montants"}, "idem": {"0123456789abcdef-0123"}}
	for _, m := range ms {
		form.Set("part-"+itoa(m.ID), "10")
	}
	count := func() int { b, _ := srv.st.Bills("maison", BillFilter{}); return len(b) }
	// La dernière part (Carole) est refusée par la base : les deux premières ne doivent pas rester.
	if _, err := srv.st.db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON bills WHEN NEW.what LIKE '%(Carole)'
		BEGIN SELECT RAISE(ABORT, 'panne simulée'); END`); err != nil {
		t.Fatal(err)
	}
	if rec := alice.do("POST", base+"/ajouter", form); rec.Code < 500 || count() != 0 {
		t.Fatalf("échec : code %d, %d dépenses", rec.Code, count())
	}
	if _, err := srv.st.db.Exec(`DROP TRIGGER boom`); err != nil {
		t.Fatal(err)
	}
	if loc := alice.post(base+"/ajouter", form); loc != base+"?ok=added" || count() != 3 {
		t.Fatalf("rejeu : %q, %d dépenses, attendu 3", loc, count())
	}
}
