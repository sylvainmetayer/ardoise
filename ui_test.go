package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestNoticesAreTranslated(t *testing.T) {
	for code, fr := range notices {
		if _, ok := en[fr]; !ok {
			t.Errorf("message %q : pas de traduction anglaise pour %q", code, fr)
		}
	}
}

func TestSuccessNotice(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	wants(t, alice.page(base+"/reglages?ok=created"), `role="status">Projet créé.`)
	ids := ""
	ms, _ := srv.st.Members("maison", 0)
	ids = itoa(ms[0].ID)
	loc := alice.post(base+"/ajouter", url.Values{"amount": {"5"}, "what": {"Pain"}, "payer": {ids}, "for": {ids}, "date": {"2026-12-10"}})
	if loc != base+"?ok=added" {
		t.Fatalf("arrivée après la saisie : %q", loc)
	}
	wants(t, alice.page(loc), `role="status">Dépense enregistrée.`)
	wants(t, alice.page(base), `<a class="skip" href="/p/maison/ajouter">`) // au clavier, sans traverser la liste
	if body := alice.do("GET", loc, nil, "Accept-Language", "en").Body.String(); !strings.Contains(body, "Expense saved.") {
		t.Error("message non traduit")
	}
	// Une valeur hors de la liste n'affiche rien, et le texte de l'adresse n'est jamais repris.
	for _, v := range []string{"zzz", "<b>piraté</b>", "", "added%00"} {
		body := alice.page(base + "?ok=" + url.QueryEscape(v))
		if strings.Contains(body, `role="status"`) || strings.Contains(body, "piraté") {
			t.Errorf("?ok=%q affiche un message", v)
		}
	}
	// Chaque formulaire qui réussit nomme son message.
	post := func(path string, form url.Values, want string) {
		t.Helper()
		if got := alice.post(path, form); !strings.HasSuffix(got, "?ok="+want) {
			t.Errorf("POST %s : %q, attendu ?ok=%s", path, got, want)
		}
	}
	post(base+"/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}}, "member-added")
	post(base+"/membres", url.Values{"id": {ids}, "name": {"alice"}, "weight": {"1"}, "activated": {"1"}}, "member-saved")
	post(base+"/nom", url.Values{"name": {"Maison 2"}}, "renamed")
	post(base+"/ntfy", url.Values{}, "ntfy")
	post(base+"/rembourser", url.Values{"from": {ids}, "to": {itoa(ms[0].ID + 1)}, "amount": {"1"}}, "settled")
	post(base+"/liens", url.Values{"member": {ids}, "level": {"2"}}, "link-added")
}

func TestPrettyNotFound(t *testing.T) {
	srv, c := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice, anon := browser{t, h, "alice"}, browser{t, h, ""}
	rec := alice.do("GET", "/nimporte/quoi", nil)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "Page introuvable") || !strings.Contains(rec.Body.String(), `href="/projets"`) {
		t.Errorf("page inconnue : %d %s", rec.Code, rec.Body)
	}
	if body := alice.do("GET", "/nimporte/quoi", nil, "Accept-Language", "en").Body.String(); !strings.Contains(body, "Page not found") {
		t.Error("404 non traduite")
	}
	// Sans identité : la même page, sans lien vers les projets ni vers le compte.
	rec = anon.do("GET", "/nimporte/quoi", nil)
	if rec.Code != 404 || strings.Contains(rec.Body.String(), "/projets") || strings.Contains(rec.Body.String(), "/compte") {
		t.Errorf("page inconnue sans identité : %d %s", rec.Code, rec.Body)
	}
	// L'API garde sa réponse brute, et l'avatar reste une erreur que MoneyBuster ne décode pas comme une image.
	for _, p := range []string{"/index.php/avatar/ana/45", "/index.php/apps/cospend/nope", "/ocs/v2.php/nope", "/remote.php/dav/files"} {
		for _, u := range []string{"alice", ""} {
			code, body := raw(c.h, "GET", p, nil, u, "")
			if code != 404 || body != "404 page not found" {
				t.Errorf("%s : %d %q, la réponse de l'API a changé", p, code, body)
			}
		}
	}
	if code, _ := raw(h, "GET", "/status.php", nil, "", ""); code != 200 {
		t.Errorf("GET /status.php : %d", code)
	}
	if code, _ := raw(h, "POST", "/status.php", url.Values{}, "", ""); code != 405 {
		t.Errorf("POST /status.php : %d", code)
	}
}

func TestGuestLinkConfirmAndJournal(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	ms, _ := srv.st.Members("maison", 0)
	alice.post(base+"/liens", url.Values{"member": {itoa(ms[1].ID)}, "level": {"2"}})
	links, _ := srv.st.Links("maison")
	id := itoa(links[0].ID)

	page := alice.page(base + "/reglages/acces")
	// Un lien = un <details> fermé ; le retrait demande une confirmation dans un second <details>, sans script.
	i := strings.Index(page, `<summary><span class="two">Zoé<span>Saisie</span></span></summary>`)
	if i < 0 || strings.Contains(page[i-30:i], "open") {
		t.Fatalf("lien d'invité pas dans un details fermé")
	}
	wants(t, page, `<summary>Retirer le lien</summary>`, "Le lien de Zoé cessera de fonctionner. C’est sans retour.",
		"Oui, retirer le lien", `loading="lazy"`, `action="`+base+`/liens/`+id+`/supprimer"`)
	if strings.Contains(page, "aria-label=\"Retirer le lien") {
		t.Error("le bouton de retrait n'est plus derrière la confirmation")
	}
	// Rien ne se retire par une adresse ouverte en GET.
	if rec := alice.do("GET", base+"/liens/"+id+"/supprimer", nil); rec.Code == 200 || rec.Code == 303 {
		t.Errorf("GET du retrait : %d", rec.Code)
	}
	if l, _ := srv.st.Links("maison"); len(l) != 1 {
		t.Fatal("lien retiré sans confirmation")
	}
	alice.post(base+"/liens/"+id+"/supprimer", nil)
	// Une ancienne ligne « share » reste lisible.
	srv.st.AddJournal("maison", 1, "alice", "share", "bob", 0)
	j := alice.page(base + "/journal")
	wants(t, j, "a créé le lien d’invité Zoé", "a retiré le lien d’invité Zoé", "a changé les partages bob")
	if strings.Contains(j, links[0].Token) {
		t.Error("le jeton du lien est dans le journal")
	}
	wants(t, alice.do("GET", base+"/journal", nil, "Accept-Language", "en").Body.String(), "created the guest link Zoé", "removed the guest link Zoé")
	// Retirer un lien qui n'existe pas n'écrit rien.
	alice.post(base+"/liens/9999/supprimer", nil)
	if n := strings.Count(alice.page(base+"/journal"), "a retiré le lien"); n != 1 {
		t.Errorf("%d lignes de retrait", n)
	}
}

func TestSettingsLayout(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"2"}, "activated": {"1"}})
	ms, _ := srv.st.Members("maison", 0)
	alice.post(base+"/liens", url.Values{"member": {itoa(ms[1].ID)}, "level": {"2"}})
	links, _ := srv.st.Links("maison")

	// Le menu : aucun formulaire, l'état de chaque page sous sa ligne ; l'affichage est dans le compte.
	menu := alice.page(base + "/reglages")
	wants(t, menu, "alice, Zoé", "1 compte, 1 lien d’invité", "Dernière action le", "Vide", "Aucune en cours")
	if strings.Contains(menu, "<form") || strings.Contains(menu, "data-set-mode") {
		t.Error("le menu a des formulaires ou l'affichage")
	}
	// Un nom accessible distinct par champ.
	wants(t, alice.page(base+"/reglages/personnes"), `aria-label="Nom : Zoé"`, `aria-label="Nom : alice"`, `aria-label="Parts : Zoé"`, "2 parts")
	// L'erreur est à côté du champ, sa ligne ouverte, et pas en tête de page.
	rec := alice.do("POST", base+"/membres", url.Values{"id": {itoa(ms[1].ID)}, "name": {"Zoé"}, "weight": {"0"}})
	body := rec.Body.String()
	if rec.Code != 422 || strings.Count(body, `<details class="more" open>`) != 1 || strings.Contains(body, `class="notice" role="alert"`) {
		t.Errorf("parts refusées : %d", rec.Code)
	}
	wants(t, body, `<p class="help help-error" role="alert">`, "doivent être un nombre plus grand que zéro")
	// Le curseur va sur le champ refusé, et sur lui seul : le navigateur y descend.
	wants(t, body, `aria-label="Parts : Zoé" autofocus>`)
	if strings.Count(body, " autofocus") != 1 {
		t.Errorf("%d champs prennent le curseur", strings.Count(body, " autofocus"))
	}
	for path, form := range map[string]url.Values{
		"/membres":    {"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}},
		"/categories": {"id": {"0"}, "name": {""}},
		"/nom":        {"name": {""}},
		"/liens":      {"member": {"999999"}, "level": {"2"}},
	} {
		if n := strings.Count(alice.do("POST", base+path, form).Body.String(), " autofocus"); n != 1 {
			t.Errorf("%s refusé : %d champs prennent le curseur", path, n)
		}
	}
	wants(t, alice.page("/compte"), "Affichage", "data-set-mode", `name="lang"`)
	if strings.Contains(alice.page("/compte"), `<h2>Langue`) {
		t.Error("la langue n'a plus de titre à part")
	}

	// Chaque niveau : le menu ne montre que ce qui s'ouvre, et le serveur refuse le reste.
	pages := map[string]int{"listes": levelMaintainer, "acces": levelAdmin, "plafonds": levelAdmin, "notifications": levelAdmin, "projet": levelAdmin}
	for level, user := range map[int]string{levelViewer: "lea", levelParticipant: "paul", levelMaintainer: "marc", levelAdmin: "ada"} {
		b := browser{t, h, user}
		b.page("/projets")
		if err := srv.st.SetUserShare("maison", user, level); err != nil {
			t.Fatal(err)
		}
		menu := b.page(base + "/reglages")
		wants(t, menu, base+"/repetees", base+"/corbeille", base+"/journal", base+"/reglages/personnes")
		for section, need := range pages {
			if rec := b.do("GET", base+"/reglages/"+section, nil); (rec.Code == 200) != (level >= need) {
				t.Errorf("%s, %s : code %d", user, section, rec.Code)
			}
			// Les plafonds n'ont de ligne que s'il y a des catégories.
			if got := strings.Contains(menu, base+"/reglages/"+section); got != (level >= need) {
				t.Errorf("%s : ligne %s montrée %v", user, section, got)
			}
		}
		if got := strings.Contains(menu, base+"/actual"); got != (level >= levelParticipant) {
			t.Errorf("%s : ligne Actual %v", user, got)
		}
		if got := strings.Contains(b.page(base+"/reglages/personnes"), `name="weight"`); got != (level >= levelMaintainer) {
			t.Errorf("%s : formulaires des personnes %v", user, got)
		}
	}

	// L'invité : un menu très court, ses personnes en texte, et l'affichage en bas.
	g := "/i/" + links[0].Token
	guest := browser{t, h, ""}
	body = guest.page(g + "/reglages")
	wants(t, body, g+"/repetees", g+"/corbeille", g+"/journal", g+"/reglages/personnes", g+"/export.csv", `data-set-mode`, `action="`+g+`/langue"`, "À propos")
	for section := range pages {
		if strings.Contains(body, "/reglages/"+section) {
			t.Errorf("invité : ligne %s montrée", section)
		}
		if rec := guest.do("GET", g+"/reglages/"+section, nil); rec.Code != 404 {
			t.Errorf("invité, %s : code %d", section, rec.Code)
		}
	}
	people := guest.page(g + "/reglages/personnes")
	wants(t, people, "Zoé", "2 parts, c’est toi")
	if strings.Contains(people, "<form") {
		t.Error("l'invité voit des formulaires")
	}
	wants(t, guest.do("GET", g+"/reglages", nil, "Accept-Language", "en").Body.String(), "Repeated expenses", "Who takes part")
	wants(t, guest.page(g), g+"/repetees", `<summary class="btn btn-quiet">Plus</summary>`)
}

func TestResultCount(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	ms, _ := srv.st.Members("maison", 0)
	me := itoa(ms[0].ID)
	for _, w := range []string{"Pain", "Pâtes", "Loyer"} {
		alice.post(base+"/ajouter", url.Values{"amount": {"5"}, "what": {w}, "payer": {me}, "for": {me}, "date": {"2026-12-10"}})
	}
	wants(t, alice.page(base+"?q=P"), "2 dépenses trouvées")
	wants(t, alice.page(base+"?q=Pain"), "1 dépense trouvée")
	wants(t, alice.page(base+"?q=zzz"), "Aucune dépense ne correspond")
	if strings.Contains(alice.page(base+"?q=zzz"), "trouvée") || strings.Contains(alice.page(base), "trouvée") {
		t.Error("compte affiché sans résultat ou sans recherche")
	}
	wants(t, alice.do("GET", base+"?q=P", nil, "Accept-Language", "en").Body.String(), "2 expenses found")
}

func TestStatBarsShareTheNumberBase(t *testing.T) {
	rows := statRows(map[string]float64{"a": 75, "b": 25}, []string{"a", "b"})
	if rows[0].Pct != 75 || rows[1].Pct != 25 {
		t.Errorf("barres %d et %d, la part écrite est 75 et 25", rows[0].Pct, rows[1].Pct)
	}
	if rows := statRows(map[string]float64{"a": 10}, []string{"a"}); rows[0].Pct != 100 {
		t.Errorf("une seule catégorie : %d", rows[0].Pct)
	}
}

// La lecture de ticket du site (#7) n'apparaît que si le serveur porte le moteur : champ, script et politique de
// sécurité de la seule page de saisie ; ses fichiers sont servis par leur nom, et rien d'autre du dossier.
func TestTicketOnTheSite(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	if strings.Contains(alice.page("/p/maison/ajouter"), "ticket-file") {
		t.Error("sans -ocr-dir, la page ne doit rien proposer")
	}
	if rec := alice.do("GET", "/static/ocr/det.ort", nil); rec.Code != 404 {
		t.Errorf("sans -ocr-dir : code %d", rec.Code)
	}
	srv.ocrDir = t.TempDir()
	os.WriteFile(filepath.Join(srv.ocrDir, "det.ort"), []byte("modele"), 0o644)
	os.WriteFile(filepath.Join(srv.ocrDir, "secret.txt"), []byte("non"), 0o644)
	rec := alice.do("GET", "/p/maison/ajouter", nil)
	wants(t, rec.Body.String(), `id="ticket-file"`, `id="ticket-kept"`, `data-unkeep=`, `src="/static/ticket.js?v=`, `data-ocr="/static/ocr/"`)
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "'wasm-unsafe-eval'") {
		t.Errorf("politique de la page de saisie : %q", csp)
	}
	if csp := alice.do("GET", "/p/maison", nil).Header().Get("Content-Security-Policy"); strings.Contains(csp, "wasm") {
		t.Errorf("les autres pages gardent la politique stricte : %q", csp)
	}
	if rec := alice.do("GET", "/static/ocr/det.ort", nil); rec.Code != 200 || rec.Body.String() != "modele" {
		t.Errorf("modèle : code %d", rec.Code)
	}
	for _, p := range []string{"/static/ocr/secret.txt", "/static/ocr/"} {
		if rec := alice.do("GET", p, nil); rec.Code != 404 {
			t.Errorf("%s ne doit pas être servi", p)
		}
	}
	// Une saisie refusée garde le champ ; une dépense rouverte n'a pas de saisie par articles, donc ni champ ni politique élargie.
	rec = alice.do("POST", "/p/maison/ajouter", url.Values{"amount": {"abc"}})
	if csp := rec.Header().Get("Content-Security-Policy"); rec.Code != 422 || !strings.Contains(csp, "wasm") || !strings.Contains(rec.Body.String(), `id="ticket-file"`) {
		t.Errorf("saisie refusée : code %d, politique %q", rec.Code, csp)
	}
	if rec := alice.do("GET", "/static/ticket.js", nil); rec.Code != 200 {
		t.Errorf("script : code %d", rec.Code)
	}
}

func TestTabsAndFocus(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	ms, _ := srv.st.Members("maison", 0)
	me := itoa(ms[0].ID)
	alice.post(base+"/ajouter", url.Values{"amount": {"5"}, "what": {"Pain"}, "payer": {me}, "for": {me}, "date": {"2026-12-10"}})
	bills, _ := srv.st.Bills("maison", BillFilter{})
	tab := regexp.MustCompile(`<a href="` + base + `"( aria-current="[a-z]+")?>Dépenses`)
	if m := tab.FindStringSubmatch(alice.page(base)); m == nil || m[1] != ` aria-current="page"` {
		t.Errorf("onglet sur sa page : %q", m)
	}
	for _, p := range []string{base + "/d/" + itoa(bills[0].ID), base + "/ajouter", base + "/corbeille"} {
		body := alice.page(p)
		if strings.Contains(body, `aria-current="page"`) && p != base+"/corbeille" {
			t.Errorf("%s : aria-current=page sur une sous-page", p)
		}
		if p == base+"/corbeille" {
			wants(t, body, `/reglages" aria-current="true"`)
		} else {
			wants(t, body, `aria-current="true">Dépenses`)
		}
	}
	// Le premier champ en erreur reçoit le focus, et un seul.
	focus := func(form url.Values) []string {
		rec := alice.do("POST", base+"/ajouter", form)
		return regexp.MustCompile(`<[^>]*\bautofocus\b[^>]*>`).FindAllString(rec.Body.String(), -1)
	}
	only := func(got []string, id string) {
		t.Helper()
		if len(got) != 1 || !strings.Contains(got[0], `id="`+id+`"`) && !strings.Contains(got[0], `name="`+id+`"`) {
			t.Errorf("autofocus attendu sur %s, reçu %v", id, got)
		}
	}
	only(focus(url.Values{"amount": {"5"}, "payer": {me}, "for": {me}, "date": {"2026-12-10"}}), "what")
	only(focus(url.Values{"amount": {"x"}, "payer": {me}, "for": {me}, "date": {"2026-12-10"}}), "amount")
	only(focus(url.Values{"amount": {"5"}, "what": {"a"}, "payer": {me}, "date": {"2026-12-10"}}), "for")
	only(focus(url.Values{"amount": {"5"}, "what": {"a"}, "payer": {me}, "for": {me}, "date": {"pas une date"}}), "date")
	wants(t, alice.page(base+"/ajouter"), `id="amount"`)
	if !strings.Contains(alice.page(base+"/ajouter"), "autofocus") {
		t.Error("le montant n'a plus le focus à l'ouverture")
	}
	// Champs facultatifs dits dans l'étiquette.
	wants(t, alice.page(base+"/ajouter"), "Catégorie (facultatif)", "Moyen de paiement (facultatif)", "Commentaire (facultatif)")
}

func TestBareMoneyBusterPageAndSmallThings(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	for _, body := range []string{alice.page("/index.php/login/flow"), alice.do("POST", "/index.php/login/flow", url.Values{}).Body.String()} {
		if strings.Contains(body, "top-account") || strings.Contains(body, `class="wordmark" href`) || strings.Contains(body, `aria-label="Ardoise, tous`) {
			t.Error("l'en-tête garde ses liens")
		}
	}
	// Aucun lien vers l'appli : la page s'ouvre dans la fenêtre de connexion de MoneyBuster.
	wants(t, alice.page("/index.php/login/flow"), "Connecter")
	if strings.Contains(alice.page("/index.php/login/flow"), `href="/projets"`) {
		t.Error("la page de connexion mène à l'appli")
	}
	// /projets vide : « Créer » est le bouton principal ; plus avec un projet.
	if body := alice.page("/projets"); !strings.Contains(body, `class="btn btn-primary" type="submit">Créer`) {
		t.Error("Créer n'est pas le bouton principal d'une liste vide")
	}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	if body := alice.page("/projets"); strings.Contains(body, "btn-primary") {
		t.Error("Créer reste principal avec un projet")
	}
	// Manifest : l'icône 512 déclarée en deux entrées, any puis maskable.
	raw, err := os.ReadFile("static/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Icons []struct{ Sizes, Purpose string }
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var purposes []string
	for _, i := range m.Icons {
		if i.Sizes == "512x512" {
			purposes = append(purposes, i.Purpose)
		}
	}
	if strings.Join(purposes, ",") != "any,maskable" {
		t.Errorf("icônes 512 : %v", purposes)
	}
}

// Un GET sur une route du web réservée au POST garde son 405, l'adresse nue de
// l'API garde sa réponse brute, et une barre de stats reste entre 0 et 100 même si le total s'annule.
func TestMethodNotAllowedAndBarBounds(t *testing.T) {
	_, c := setup(t)
	if code, _ := raw(c.h, "GET", "/langue", nil, "", ""); code != 405 {
		t.Errorf("GET sur une route POST : %d", code)
	}
	for _, p := range []string{"/index.php", "/remote.php", "/ocs", "/status.php/x"} {
		if code, body := raw(c.h, "GET", p, nil, "", ""); code != 404 || strings.Contains(body, "<html") {
			t.Errorf("%s : %d, corps habillé : %v", p, code, strings.Contains(body, "<html"))
		}
	}
	for _, r := range statRows(map[string]float64{"a": 10, "b": -10}, []string{"a", "b"}) {
		if r.Pct < 0 || r.Pct > 100 {
			t.Errorf("barre hors bornes : %+v", r)
		}
	}
}

// La page de connexion nomme l'appli qui l'ouvre : Cowspent se signale dans son User-Agent.
func TestLoginFlowNamesTheApp(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	alice := browser{t, srv.routes(), "alice"}
	wants(t, alice.page("/index.php/login/flow"), "Connecter MoneyBuster au compte alice ?")
	ua := "Mozilla/5.0 (Linux; Android 14) Google Pixel 7 (Cowspent/Android)"
	wants(t, alice.do("GET", "/index.php/login/flow", nil, "User-Agent", ua).Body.String(), "<h1>Connecter Cowspent</h1>", "Connecter Cowspent au compte alice ?")
	wants(t, alice.do("POST", "/index.php/login/flow", url.Values{}, "User-Agent", ua).Body.String(), "Ouvrir Cowspent", "« Cowspent, ")
}

// Le chargement automatique (static/suite.js) tient à ces repères, et « Plus anciennes » reste un lien sans script.
func TestListAutoLoad(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	ms, _ := srv.st.Members("maison", 0)
	me := itoa(ms[0].ID)
	for range pageSize + 1 {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"5"}, "what": {"Pain"}, "payer": {me}, "for": {me}, "date": {"2026-12-10"}})
	}
	wants(t, alice.page("/p/maison"), `id="liste"`, `href="/p/maison?page=1" data-suite="auto"`, `src="/static/suite.js?v=`)
	wants(t, alice.page("/p/maison?sel=1"), `data-suite="clic"`) // le formulaire est sous la liste : elle ne s'allonge pas toute seule
	if strings.Contains(alice.page("/p/maison?page=1"), "suite.js") {
		t.Error("dernière page : plus rien à charger")
	}
}

// Une dépense supprimée entre deux chargements : la suite demandée par suite.js reprend la fin de la page d'avant,
// et celle qui est remontée d'une page n'est pas perdue. Sans l'en-tête, la page reste la même qu'avant.
func TestListAutoLoadAfterDelete(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	ms, _ := srv.st.Members("maison", 0)
	me := itoa(ms[0].ID)
	day := time.Date(2026, 9, 1, 0, 0, 0, 0, time.Local)
	for i := 1; i <= pageSize+10; i++ { // D60 est la plus récente, D10 la première de la suite
		alice.post("/p/maison/ajouter", url.Values{"amount": {"5"}, "what": {fmt.Sprintf("D%02d", i)}, "payer": {me}, "for": {me}, "date": {day.AddDate(0, 0, i).Format("2006-01-02")}})
	}
	newest := allBills(t, srv, "maison")[0]
	for _, b := range allBills(t, srv, "maison") {
		if b.Timestamp > newest.Timestamp {
			newest = b
		}
	}
	alice.post("/p/maison/d/"+itoa(newest.ID)+"/supprimer", nil)
	if strings.Contains(alice.page("/p/maison?page=1"), "D10") {
		t.Fatal("sans suppression visible : le test ne prouve rien")
	}
	next := alice.do("GET", "/p/maison?page=1", nil, "X-Suite", "1").Body.String()
	wants(t, next, "D10", "D19", "D01")
	if strings.Contains(next, "D20") {
		t.Error("plus de dix lignes reprises")
	}
	who := "/p/maison/soldes/" + me
	if page := alice.do("GET", who+"?page=1", nil, "X-Suite", "1").Body.String(); !strings.Contains(page, "D10") || strings.Contains(alice.page(who+"?page=1"), "D10") {
		t.Error("détail d'un solde : la suite ne reprend pas la fin de la page d'avant")
	}
}
