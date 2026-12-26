package main

import (
	"math"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

const actualCSV = "\xef\xbb\xbfAccount,Date,Payee,Notes,Category_Group,Category,Amount,Split_Amount,Cleared\n" +
	"Courant,2026-12-20,Biocoop,#ardoise,Vie,COURSES,-42.5,0,Cleared\n" +
	"Courant,2026-12-21,Marché,(SPLIT INTO 2) #ardoise,,,0,-30,Cleared\n" +
	"Courant,2026-12-21,,(SPLIT 1 OF 2) fromage #ardoise,Vie,Inconnue,-20,0,Cleared\n" +
	"Courant,2026-12-21,'-Bar-,(SPLIT 2 OF 2) ,Vie,,-10,0,Cleared\n" +
	"Courant,2026-12-22,Café,,Vie,,-3,0,Cleared\n" +
	"Courant,2026-12-22,Café,,Vie,,-3,0,Cleared\n" +
	"Courant,2026-12-23,Employeur,,,,1000,0,Cleared\n"

func (b browser) actualFile(path, data string) *httptest.ResponseRecorder {
	b.t.Helper()
	body, ct := multipartBody(b.t, "export.csv", []byte(data))
	req := httptest.NewRequest("POST", path, body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Remote-User", b.user)
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec
}

// actualForm relit le formulaire de tri tel que le navigateur le renverrait.
func actualForm(t *testing.T, body string) url.Values {
	t.Helper()
	f := url.Values{}
	for _, m := range regexp.MustCompile(`<input[^>]*>`).FindAllString(body, -1) {
		name, val := regexp.MustCompile(` name="([^"]*)"`).FindStringSubmatch(m), regexp.MustCompile(` value="([^"]*)"`).FindStringSubmatch(m)
		if name == nil || val == nil || strings.Contains(m, "checkbox") && !strings.Contains(m, " checked") {
			continue
		}
		f.Add(name[1], val[1])
	}
	if m := regexp.MustCompile(`<option value="(\d+)" selected>`).FindStringSubmatch(body); m != nil {
		f.Set("payer", m[1])
	}
	return f
}

func TestActual(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice := browser{t, h, "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	base := "/p/maison"
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	if !strings.Contains(alice.page(base+"/reglages"), base+"/actual") {
		t.Error("pas de lien dans les réglages")
	}

	rec := alice.actualFile(base+"/actual", actualCSV)
	f := actualForm(t, rec.Body.String())
	if rec.Code != 200 || len(f["what"]) != 5 || len(f["pick"]) != 5 {
		t.Fatalf("tri : %d, %v", rec.Code, f)
	}
	if got := strings.Join(f["what"], "|"); got != "Biocoop|fromage|-Bar-|Café|Café" {
		t.Errorf("libellés : %s", got)
	}
	if f.Get("cat") == "0" || f["cat"][1] != "0" || !strings.Contains(rec.Body.String(), "1 rentrée d’argent") {
		t.Errorf("catégories ou rentrées : %v", f["cat"])
	}

	// Une opération décochée n'entre pas ; le même envoi deux fois n'ajoute rien de plus.
	f["pick"] = []string{"0", "1", "2", "3"}
	for range 2 {
		if rec := alice.do("POST", base+"/actual/ajouter", f); rec.Code != 303 {
			t.Fatalf("ajout : %d %s", rec.Code, rec.Body)
		}
	}
	// Retour arrière, libellé corrigé, une case de plus : seule l'opération nouvelle s'ajoute.
	first := f
	bal, bills := balancesOf(t, srv, "maison")
	if len(bills) != 4 || bal["alice"] != 37.75 || bal["Zoé"] != -37.75 {
		t.Fatalf("%d dépenses, soldes %v", len(bills), bal)
	}

	// Le même fichier : tout est signalé et décoché, sauf le second café, laissé de côté au premier envoi.
	f = actualForm(t, alice.actualFile(base+"/actual", actualCSV).Body.String())
	if got := strings.Join(f["pick"], ","); got != "4" {
		t.Errorf("cochées au second passage : %s", got)
	}

	// Refus : rien de coché, libellé vide, payeur d'ailleurs, montant falsifié, catégorie d'un autre projet (ignorée).
	for name, c := range map[string]struct {
		k    string
		v    []string
		code int
	}{
		"rien de coché": {"pick", nil, 422}, "libellé vide": {"what", []string{"a", "b", "c", "d", " "}, 422}, "payeur": {"payer", []string{"9999"}, 422},
		"montant": {"amount", []string{"1", "1", "1", "1", "-5"}, 400}, "date": {"date", []string{"x", "x", "x", "x", "x"}, 400}, "lignes": {"cat", []string{"0"}, 400},
	} {
		g := url.Values{}
		for k, v := range f {
			g[k] = v
		}
		g[c.k] = c.v
		if rec := alice.do("POST", base+"/actual/ajouter", g); rec.Code != c.code {
			t.Errorf("%s : %d au lieu de %d", name, rec.Code, c.code)
		}
	}
	if _, bills := balancesOf(t, srv, "maison"); len(bills) != 4 {
		t.Errorf("un envoi refusé a écrit : %d dépenses", len(bills))
	}

	first["pick"], first["what"][0] = []string{"0", "1", "2", "3", "4"}, "Biocoop du marché"
	if rec := alice.do("POST", base+"/actual/ajouter", first); rec.Code != 303 {
		t.Fatalf("renvoi : %d", rec.Code)
	}
	if _, bills := balancesOf(t, srv, "maison"); len(bills) != 5 {
		t.Errorf("après un retour arrière : %d dépenses au lieu de 5", len(bills))
	}

	// La dépense du même jour l'emporte sur la fenêtre de quatre jours, quel que soit l'ordre du fichier.
	alice.post(base+"/ajouter", url.Values{"amount": {"7"}, "what": {"Pain"}, "payer": {f.Get("payer")}, "for": {f.Get("payer")}, "date": {"2026-11-16"}})
	g := actualForm(t, alice.actualFile(base+"/actual", "Date,Payee,Amount\n2026-11-19,Pain,-7\n2026-11-16,Pain,-7\n").Body.String())
	if got := strings.Join(g["pick"], ","); got != "0" {
		t.Errorf("même jour d'abord : cochées %s", got)
	}

	// Mère d'une opération découpée, gardée seule par le filtre d'Actual : elle porte le total.
	g = actualForm(t, alice.actualFile(base+"/actual", "Date,Payee,Notes,Amount,Split_Amount\n2026-11-02,,(SPLIT INTO undefined) Marché #ardoise,0,-30\n").Body.String())
	if g.Get("what") != "Marché" || g.Get("amount") != "30.00" {
		t.Errorf("mère seule : %v", g)
	}

	for name, c := range map[string]string{"vraiment vide": "", "autre fichier": "a,b\n1,2\n", "montant": "Date,Payee,Amount\n2026-12-20,x,douze\n", "date": "Date,Payee,Amount\n20/12/2026,x,-1\n",
		"vide": "Date,Payee,Amount\n", "trop": "Date,Payee,Amount\n" + strings.Repeat("2026-12-20,x,-1\n", actualMax+1)} {
		if rec := alice.actualFile(base+"/actual", c); rec.Code != 422 {
			t.Errorf("%s : %d", name, rec.Code)
		}
	}
	// TREK : payeur par ligne, remboursement laissé de côté, dates dans la langue de TREK, dépense sans date.
	alice.post("/projets", url.Values{"name": {"Voyage"}})
	alice.post("/p/voyage/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	const trekHead = "\xef\xbb\xbfDate;Name;Category;Amount;Currency;Amount (EUR);Note\r\n"
	ms, _ := srv.st.Members("voyage", 0)
	if len(ms) != 2 || ms[1].Name != "Zoé" {
		t.Fatalf("membres du voyage : %+v", ms)
	}
	trek := alice.actualFile("/p/voyage/actual", trekHead+";Assurance;Autre;10.00;EUR;10.00;\r\n03/08/2026;\"Dîner; tapas\";Repas;1200.00;SEK;108.40;\r\n"+
		"14/08/2026;Musée;Activités;20.00;EUR;20.00;\r\n15/08/2026;Retour;Autre;-5.00;EUR;-5.00;\r\n")
	tf := actualForm(t, trek.Body.String())
	if len(tf["what"]) != 3 || tf["what"][1] != "Dîner; tapas" || tf["amount"][1] != "108.40" || tf["date"][1] != "2026-08-03" || strings.Count(trek.Body.String(), `name="who"`) != 3 {
		t.Fatalf("tri TREK : %d %v", trek.Code, tf)
	}
	zoe := itoa(ms[1].ID)
	tf["who"] = []string{itoa(ms[0].ID), zoe, "9999"}
	if rec := alice.do("POST", "/p/voyage/actual/ajouter", tf); rec.Code != 422 {
		t.Errorf("payeur inconnu sur une ligne : %d", rec.Code)
	}
	tf["who"] = []string{itoa(ms[0].ID), zoe}
	if rec := alice.do("POST", "/p/voyage/actual/ajouter", tf); rec.Code != 400 {
		t.Errorf("un payeur manque : %d", rec.Code)
	}
	if len(tf["pick"]) != 2 {
		t.Errorf("une dépense sans date doit arriver décochée : %v", tf["pick"])
	}
	tf["who"], tf["pick"] = []string{itoa(ms[0].ID), zoe, zoe}, []string{"0", "1", "2"}
	if rec := alice.do("POST", "/p/voyage/actual/ajouter", tf); rec.Code != 303 {
		t.Fatalf("ajout TREK : %d", rec.Code)
	}
	if bal, bills := balancesOf(t, srv, "voyage"); len(bills) != 3 || math.Abs(bal["Zoé"]-59.2) > 0.001 {
		t.Errorf("TREK : %d dépenses, soldes %v", len(bills), bal)
	}
	for name, data := range map[string]string{
		"autre monnaie": "Date;Name;Category;Amount;Currency;Amount (USD);Note\n01/08/2026;x;y;1;USD;1;\n",
		"date":          trekHead + "3 août;x;y;1;EUR;1;\n",
		"montant":       trekHead + "03/08/2026;x;y;1;EUR;un;\n",
		"colonnes":      "Date;Name;x\n",
	} {
		if rec := alice.actualFile("/p/voyage/actual", data); rec.Code != 422 {
			t.Errorf("TREK, %s : %d", name, rec.Code)
		}
	}

	for days, want := range map[string]string{
		"03/08/2026 14/08/2026": "2026-08-03", "08/03/2026 08/12/2026": "2026-08-03", "08/03/2026 08/14/2026": "2026-08-03",
		"2026/08/03 2026/08/14": "2026-08-03", "2026.08.03. 2026.08.14.": "2026-08-03", "3.8.2026": "", "03/08/2569": "",
	} {
		body := trekHead
		for _, d := range strings.Fields(days) {
			body += strings.ReplaceAll(d, ".", ". ") + ";x;y;1;EUR;1;\n"
		}
		rows, _, ierr := readTrek([]byte(strings.TrimPrefix(body, "\xef\xbb\xbf")), "2026-12-26")
		if (ierr != nil) != (want == "") || ierr == nil && rows[0].Date != want {
			t.Errorf("dates %s : %v %v", days, rows, ierr)
		}
	}

	// Quelqu'un sans accès au projet, et la démonstration.
	if rec := (browser{t, h, "bob"}).actualFile(base+"/actual", actualCSV); rec.Code != 404 {
		t.Errorf("sans accès : %d", rec.Code)
	}
	srv.demo = true
	if rec := alice.actualFile(base+"/actual", actualCSV); rec.Code != 403 {
		t.Errorf("démonstration : %d", rec.Code)
	}
}
