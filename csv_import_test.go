package main

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (b browser) uploadFile(name string, data string) *httptest.ResponseRecorder {
	b.t.Helper()
	body, ct := multipartBody(b.t, name, []byte(data))
	req := httptest.NewRequest("POST", "/projets/importer", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Remote-User", b.user)
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec
}

// balancesOf rend le solde de chaque personne du projet, par nom, tel qu'Ardoise le calcule.
func balancesOf(t *testing.T, srv *server, pid string) (map[string]float64, []Bill) {
	t.Helper()
	ms, err := srv.st.Members(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	bills, err := srv.st.Bills(pid, BillFilter{})
	if err != nil {
		t.Fatal(err)
	}
	bal, out := Balances(ms, bills), map[string]float64{}
	for _, m := range ms {
		out[m.Name] = math.Round(bal[m.ID]*100) / 100
	}
	return out, bills
}

func TestImportIHateMoneyCSV(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	csv := "\ufeffwhat,bill_type,amount,currency,date,payer_name,payer_weight,owers\r\n" +
		"Loyer,Expense,900.0,EUR,2026-09-05,Ana,2.0,\"Ana, Bob\"\r\n" +
		"Courses,Expense,40.5,EUR,2026-09-06,Bob,1.0,\"Ana, Bob\"\r\n" +
		"Remboursement,Reimbursement,10.0,EUR,2026-09-07,Bob,1.0,Ana\r\n"
	rec := alice.uploadFile("Maison_2026.csv", csv)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/p/maison-2026/reglages?ok=imported" {
		t.Fatalf("import : %d %s %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	bal, bills := balancesOf(t, srv, "maison-2026")
	if len(bills) != 3 || bal["Ana"] != 263 || bal["Bob"] != -263 {
		t.Errorf("soldes %v, %d dépenses", bal, len(bills))
	}
	reimb := 0
	for _, b := range bills {
		if b.CategoryID == categoryReimburse {
			reimb++
		}
	}
	p, _ := srv.st.Project("maison-2026")
	if reimb != 1 || p.CurrencyName == nil || *p.CurrencyName != "EUR" {
		t.Errorf("remboursements %d, devise %v", reimb, p.CurrencyName)
	}
}

const swHead = "Date,Description,Category,Cost,Currency,Alice,Bob,Carol\n"

func TestImportSplitwiseCSV(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	csv := swHead +
		"2026-05-01,Courses,Groceries,30.00,EUR,20.00,-10.00,-10.00\n" +
		"2026-05-02,Resto,Restaurants,50.00,EUR,-10.00,30.00,-20.00\n" +
		"2026-05-03,Bob paid Carol,Payment,10.00,EUR,0.00,10.00,-10.00\n" +
		"2026-05-04,Cadeau,General,60.00,EUR,40.00,30.00,-70.00\n" + // deux payeurs
		"2026-05-04,Seul,General,100.00,EUR,0.00,0.00,0.00\n" +
		",,,,,,,\n" +
		"2026-05-04,Total balance,,,EUR,50.00,60.00,-110.00\n"
	rec := alice.uploadFile("voyage.csv", csv)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	bal, bills := balancesOf(t, srv, "voyage")
	if bal["Alice"] != 50 || bal["Bob"] != 60 || bal["Carol"] != -110 {
		t.Errorf("soldes %v", bal)
	}
	if len(bills) != 6 { // 1 + 2 + 1 + 2 ; la dépense sans solde est ignorée
		t.Errorf("%d dépenses, attendu 6", len(bills))
	}
	cats, _ := srv.st.Labels("voyage", "categories", "a")
	if len(cats) != 3 { // Groceries, Restaurants, General ; « Payment » n'est pas une catégorie
		t.Errorf("%d catégories", len(cats))
	}
}

func TestImportCSVRefusals(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	ihm := "what,bill_type,amount,currency,date,payer_name,payer_weight,owers\n"
	cases := map[string]struct{ file, body, want string }{
		"devises mélangées":    {"a.csv", swHead + "2026-05-01,A,General,10,EUR,5,-5,0\n2026-05-02,B,General,10,USD,5,-5,0\n", "ligne 3"},
		"devises IHM":          {"a.csv", ihm + "A,Expense,1,EUR,2026-01-01,Ana,1,Bob\nB,Expense,1,USD,2026-01-01,Ana,1,Bob\n", "ligne 3"},
		"en-tête inconnu":      {"a.csv", "a,b,c\n1,2,3\n", "Formats acceptés"},
		"vide":                 {"a.csv", "", "Formats acceptés"},
		"date illisible":       {"a.csv", swHead + "2026-05-01,A,General,10,EUR,5,-5,0\n05/02/2026,B,General,10,EUR,5,-5,0\n", "ligne 3"},
		"date IHM illisible":   {"a.csv", ihm + "A,Expense,1,EUR,hier,Ana,1,Bob\n", "ligne 2"},
		"soldes déséquilibrés": {"a.csv", swHead + "2026-05-01,A,General,10,EUR,5,-4.99,0\n", "ligne 2"},
		"montant illisible":    {"a.csv", ihm + "A,Expense,1 000,EUR,2026-01-01,Ana,1,Bob\n", "ligne 2"},
		"type inconnu":         {"a.csv", ihm + "A,Gift,1,EUR,2026-01-01,Ana,1,Bob\n", "ligne 2"},
		"guillemet bancal":     {"a.csv", ihm + "A,Expense,1,EUR,2026-01-01,\"Ana,1,Bob\n", "ligne"},
		"personne en double":   {"a.csv", "Date,Description,Category,Cost,Currency,Ana,Ana\n", "en double"},
	}
	for name, c := range cases {
		rec := alice.uploadFile(c.file, c.body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("%s : code %d, %q absent", name, rec.Code, c.want)
		}
	}
	if ids, _ := srv.st.ProjectIDsOf("alice"); len(ids) != 0 {
		t.Errorf("%d projets créés malgré les refus", len(ids))
	}
	// Un JSON Ardoise passe toujours par le même formulaire.
	good := `{"format":"ardoise-project","version":1,"project":{"name":"X"},"members":[{"id":1,"name":"A","weight":1,"activated":true}],` +
		`"categories":[],"payment_modes":[],"bills":[]}`
	if rec := alice.uploadFile("x.json", good); rec.Code != http.StatusSeeOther {
		t.Errorf("JSON : %d", rec.Code)
	}
}

func TestProjectNameFromFile(t *testing.T) {
	for in, want := range map[string]string{"Maison_2026.csv": "Maison 2026", "": "Import", ".csv": "Import", `C:\x\Été.csv`: "Été", "a\x01b.csv": "ab"} {
		if got := projectNameFromFile(in); got != want {
			t.Errorf("%q : %q, attendu %q", in, got, want)
		}
	}
}

// Un fichier forgé ne fait pas travailler le serveur au-delà des bornes : trop de personnes dans une cellule.
func TestCSVImportBoundsPeopleEarly(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	names := make([]string, 5000)
	for i := range names {
		names[i] = "p" + itoa(int64(i))
	}
	body := "what,amount,date,payer_name,owers\r\nx,1.00,2026-01-01,p0,\"" + strings.Join(names, ", ") + "\"\r\n"
	if rec := alice.uploadFile("gros.csv", body); rec.Code != 422 {
		t.Errorf("trop de personnes : code %d", rec.Code)
	}
	if ids, _ := srv.st.ProjectIDsOf("alice"); len(ids) != 0 {
		t.Errorf("%d projets créés", len(ids))
	}
}
