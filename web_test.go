package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

type browser struct {
	t    *testing.T
	h    http.Handler
	user string
}

func (b browser) do(method, path string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if b.user != "" {
		req.Header.Set("Remote-User", b.user)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec
}

func (b browser) page(path string) string {
	b.t.Helper()
	rec := b.do("GET", path, nil)
	if rec.Code != 200 {
		b.t.Fatalf("GET %s : code %d", path, rec.Code)
	}
	return rec.Body.String()
}

func (b browser) post(path string, form url.Values) string {
	b.t.Helper()
	rec := b.do("POST", path, form)
	if rec.Code != http.StatusSeeOther {
		b.t.Fatalf("POST %s : code %d au lieu d'une redirection\n%s", path, rec.Code, rec.Body)
	}
	return rec.Header().Get("Location")
}

func wants(t *testing.T, body string, parts ...string) {
	t.Helper()
	body = html.UnescapeString(body)
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Errorf("la page ne contient pas %q", p)
		}
	}
}

func TestMoney(t *testing.T) {
	for in, want := range map[float64]string{0: "0,00 €", 12.5: "12,50 €", -1234.567: "1 234,57 €", 1e6: "1 000 000,00 €"} {
		if got := money(in); got != want {
			t.Errorf("money(%v) = %q, attendu %q", in, got, want)
		}
	}
	if got := signed(-0.001); got != "0,00 €" {
		t.Errorf("un solde de bruit doit s'écrire sans signe : %q", got)
	}
	for in, want := range map[string]float64{"12,50": 12.5, "1 234.5 €": 1234.5} {
		if got, ok := parseAmount(in); !ok || got != want {
			t.Errorf("parseAmount(%q) = %v %v", in, got, ok)
		}
	}
	if _, ok := parseAmount("NaN"); ok {
		t.Error("NaN accepté")
	}
}

func TestWebFlow(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice := browser{t, h, "alice"}

	if rec := (browser{t, h, ""}).do("GET", "/projets", nil); rec.Code != 401 {
		t.Errorf("sans identité : code %d", rec.Code)
	}
	if loc := alice.do("GET", "/", nil).Header().Get("Location"); loc != "/projets" {
		t.Errorf("accueil sans projet : %q", loc)
	}
	if loc := alice.post("/projets", url.Values{"name": {"Vacances d'été"}}); loc != "/p/vacances-d-%C3%A9t%C3%A9/reglages/personnes?ok=created" {
		t.Fatalf("projet créé : %q", loc)
	}
	base := "/p/vacances-d-%C3%A9t%C3%A9"
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"Bruno"}, "weight": {"2"}, "activated": {"1"}})
	if rec := alice.do("POST", base+"/membres", url.Values{"id": {"0"}, "name": {"Bruno"}, "weight": {"1"}, "activated": {"1"}}); rec.Code != 422 {
		t.Errorf("nom en double : code %d", rec.Code)
	}
	members, _ := srv.st.Members("vacances-d-été", 0)
	if len(members) != 2 {
		t.Fatalf("membres : %v", members)
	}
	ids := map[string]string{}
	for _, m := range members {
		ids[m.Name] = itoa(m.ID)
	}

	// Saisie refusée : la page revient avec les messages, rien n'est enregistré.
	rec := alice.do("POST", base+"/ajouter", url.Values{"amount": {"abc"}, "payer": {ids["alice"]}, "date": {"2026-12-10"}})
	if rec.Code != 422 {
		t.Fatalf("saisie invalide : code %d", rec.Code)
	}
	wants(t, rec.Body.String(), "plus grand que zéro", "Écris ce que c’est", "Coche au moins une personne")

	// Alice paie 30 pour les deux : 10 pour elle (1 part), 20 pour Bruno (2 parts).
	both := []string{ids["alice"], ids["Bruno"]}
	alice.post(base+"/ajouter", url.Values{"amount": {"30,00"}, "what": {"Courses"}, "payer": {ids["alice"]}, "for": both, "date": {"2026-12-10"}, "pm": {"1"}})
	visit := alice.do("GET", base, nil)
	body := visit.Body.String()
	wants(t, body, "Courses", "30,00 €", "Tu as payé, pour tous", "ta part 10,00 €", "On te doit", "+ 20,00 €")
	if loc := alice.do("GET", "/", nil, "Cookie", strings.SplitN(visit.Header().Get("Set-Cookie"), ";", 2)[0]).Header().Get("Location"); loc != base {
		t.Errorf("accueil après visite : %q", loc)
	}
	// En-têtes des pages privées, titres distincts d'un onglet à l'autre, lien d'évitement.
	hdr := visit.Header()
	if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("en-têtes de la page : %v", hdr)
	}
	titles := map[string]bool{}
	for _, tab := range []string{"", "/soldes", "/reglages", "/stats"} {
		pg := alice.page(base + tab)
		wants(t, pg, `href="#contenu"`, `id="contenu"`)
		title := pg[strings.Index(pg, "<title>"):strings.Index(pg, "</title>")]
		if titles[title] {
			t.Errorf("titre en double : %s", title)
		}
		titles[title] = true
	}
	wants(t, alice.page(base+"?q=cour"), "Courses")
	wants(t, alice.page(base+"?q=zzz"), "Aucune dépense ne correspond")

	// Répartition à la main : deux dépenses simples, comme le web de Cospend.
	parts := url.Values{"amount": {"50"}, "what": {"Billets"}, "payer": {ids["Bruno"]}, "date": {"2026-12-09"}, "split": {"montants"},
		"part-" + ids["alice"]: {"35"}, "part-" + ids["Bruno"]: {"10"}}
	if rec := alice.do("POST", base+"/ajouter", parts); rec.Code != 422 {
		t.Errorf("montants qui ne font pas le total : code %d", rec.Code)
	}
	parts.Set("part-"+ids["Bruno"], "15")
	alice.post(base+"/ajouter", parts)
	// Parts perso : 4 pour Alice seule, le reste (6) partagé selon les parts.
	alice.post(base+"/ajouter", url.Values{"amount": {"10"}, "what": {"Glaces"}, "payer": {ids["Bruno"]}, "for": both, "date": {"2026-12-09"},
		"split": {"perso"}, "part-" + ids["alice"]: {"4"}})
	zero := int64(0)
	if n, _ := srv.st.CountBills("vacances-d-été", BillFilter{Deleted: &zero}); n != 5 {
		t.Errorf("%d dépenses au lieu de 5", n)
	}
	// Alice : +20 (courses) −35 (billets) −4 −2 (glaces) = −21.
	body = alice.page(base + "/soldes")
	wants(t, body, "alice (toi)", "− 21,00 €", "+ 21,00 €", "alice donne", "21,00 €")

	// « C'est fait » solde les comptes.
	alice.post(base+"/rembourser", url.Values{"from": {ids["alice"]}, "to": {ids["Bruno"]}, "amount": {"21.00"}})
	wants(t, alice.page(base+"/soldes"), "Personne ne doit rien à personne")
	bills, _ := srv.st.Bills("vacances-d-été", BillFilter{Deleted: &zero, Search: "→"})
	if len(bills) != 1 || bills[0].CategoryID != categoryReimburse {
		t.Fatalf("dépense de remboursement : %v", bills)
	}

	// Modifier puis mettre à la corbeille.
	edit := base + "/d/" + itoa(bills[0].ID)
	wants(t, alice.page(edit), "Modifier la dépense", `value="21"`)
	alice.post(edit, url.Values{"amount": {"20"}, "what": {"Virement"}, "payer": {ids["alice"]}, "for": {ids["Bruno"]}, "date": {"2026-12-10"}})
	wants(t, alice.page(base), "Virement", "Tu dois", "− 1,00 €")
	alice.post(edit+"/supprimer", nil)
	wants(t, alice.page(base), "− 21,00 €")

	// Une page d'un autre site ne peut pas poster un formulaire.
	if rec := alice.do("POST", base+"/nom", url.Values{"name": {"Piraté"}}, "Sec-Fetch-Site", "cross-site"); rec.Code != 403 {
		t.Errorf("formulaire posté depuis un autre site : code %d", rec.Code)
	}
	// Un autre compte ne voit ni le projet ni son existence.
	bob := browser{t, h, "bob"}
	if rec := bob.do("GET", base, nil); rec.Code != 404 {
		t.Errorf("projet d'un autre : code %d", rec.Code)
	}
	if strings.Contains(bob.page("/projets"), "Vacances") {
		t.Error("bob voit le projet d'alice dans sa liste")
	}
	// Un simple lecteur ne peut pas écrire.
	srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('vacances-d-été','u','bob',1)`)
	if rec := bob.do("POST", base+"/ajouter", url.Values{"amount": {"1"}}); rec.Code != 403 {
		t.Errorf("écriture par un lecteur : code %d", rec.Code)
	}
	wants(t, bob.page(base), "Courses")
	if rec := bob.do("POST", base+"/moi", url.Values{"id": {ids["Bruno"]}}); rec.Code != 403 {
		t.Errorf("un lecteur se lie à une personne : code %d", rec.Code)
	}
	// La pastille : l'icône du moyen de paiement faute de catégorie, et la corbeille ne s'ouvre plus par son adresse.
	wants(t, alice.page(base), `class="row-icon" aria-hidden="true">💳<`)
	if rec := alice.do("GET", edit, nil); rec.Code != 404 {
		t.Errorf("dépense à la corbeille ouverte : code %d", rec.Code)
	}

	if rec := alice.do("GET", "/static/app.css", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Hallmark") {
		t.Errorf("feuille de style : code %d", rec.Code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// mesure CI temporaire
