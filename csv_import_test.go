package main

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

// Des fichiers au hasard gardent leurs comptes au centime : la référence est tenue en centimes entiers ou en fractions.
func TestImportsAuHasard(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	euros := func(c int64) string { return new(big.Rat).SetFrac64(c, 100).FloatString(2) }
	day := func() string { return fmt.Sprintf("202%d-%02d-%02d", 4+r.Intn(3), 1+r.Intn(12), 1+r.Intn(28)) }
	names := []string{"Ana", "Bob", "Chloé", "Dan", "Eve"}
	balances := func(f *projectFile, it int) map[string]float64 {
		var ms []Member
		for _, m := range f.Members {
			ms = append(ms, Member{ID: m.ID, Name: m.Name, Weight: m.Weight, Activated: true})
		}
		var bills []Bill
		for _, b := range f.Bills {
			bills = append(bills, Bill{Amount: b.Amount, PayerID: b.PayerID, OwerIDs: b.OwerIDs})
		}
		f.Project.Name = "X"
		if e := validateProject(f); e != nil {
			t.Fatalf("cas %d : le projet converti est refusé : %v", it, e)
		}
		out, bal := map[string]float64{}, Balances(ms, bills)
		for _, m := range ms {
			out[m.Name] = bal[m.ID]
		}
		return out
	}
	for it := range 500 {
		n := 2 + r.Intn(4)

		// Splitwise : chaque ligne donne les soldes, plusieurs payeurs compris.
		var sw strings.Builder
		sw.WriteString("Date,Description,Category,Cost,Currency," + strings.Join(names[:n], ",") + "\n")
		want := make([]int64, n)
		for range 1 + r.Intn(12) {
			row, sum := make([]string, n), int64(0)
			for i := range n {
				c := int64(r.Intn(40001) - 20000)
				if i == n-1 {
					c = -sum
				}
				sum += c
				want[i] += c
				row[i] = euros(c)
			}
			fmt.Fprintf(&sw, "%s,Achat,General,%s,EUR,%s\n", day(), euros(int64(r.Intn(90000))), strings.Join(row, ","))
		}
		f, e := decodeUpload([]byte(sw.String()), "x.csv")
		if e != nil {
			t.Fatalf("cas %d, Splitwise : %v", it, e)
		}
		got := balances(f, it)
		for i, w := range want {
			if math.Abs(got[names[i]]*100-float64(w)) > 1e-4 {
				t.Fatalf("cas %d, Splitwise, %s : %v, attendu %d centimes\n%s", it, names[i], got[names[i]], w, &sw)
			}
		}

		// IHateMoney : parts au poids, montants négatifs et remboursements compris.
		ihm, exact, weights := strings.Builder{}, map[string]*big.Rat{}, map[string]int64{}
		ihm.WriteString("what,bill_type,amount,currency,date,payer_name,payer_weight,owers\n")
		type line struct {
			cents int64
			payer string
			owers []string
		}
		var ls []line
		for range 1 + r.Intn(12) {
			p := r.Perm(n)
			l := line{int64(r.Intn(60000) - 5000), names[r.Intn(n)], nil}
			for _, i := range p[:1+r.Intn(n)] {
				l.owers = append(l.owers, names[i])
			}
			if weights[l.payer] == 0 {
				weights[l.payer] = int64(1 + r.Intn(4))
			}
			ls = append(ls, l)
			fmt.Fprintf(&ihm, "Achat,%s,%s,EUR,%s,%s,%d.0,\"%s\"\n", []string{"Expense", "Reimbursement"}[r.Intn(2)], euros(l.cents), day(), l.payer, weights[l.payer], strings.Join(l.owers, ", "))
		}
		for _, nm := range names {
			exact[nm] = new(big.Rat)
		}
		for _, l := range ls {
			var tot int64
			for _, o := range l.owers {
				tot += max(weights[o], 1)
			}
			exact[l.payer].Add(exact[l.payer], big.NewRat(l.cents, 1))
			for _, o := range l.owers {
				exact[o].Sub(exact[o], big.NewRat(l.cents*max(weights[o], 1), tot))
			}
		}
		if f, e = decodeUpload([]byte(ihm.String()), "x.csv"); e != nil {
			t.Fatalf("cas %d, IHateMoney : %v", it, e)
		}
		for nm, v := range balances(f, it) {
			if w, _ := exact[nm].Float64(); math.Abs(v*100-w) > 1e-4 {
				t.Fatalf("cas %d, IHateMoney, %s : %v, attendu %v centimes\n%s", it, nm, v, w, &ihm)
			}
		}

		// Actual : les sorties d'argent, au centime, et les rentrées comptées à part.
		act, out, in := strings.Builder{}, int64(0), 0
		act.WriteString("Account,Date,Payee,Notes,Category,Amount,Split_Amount,Cleared\n")
		for range 1 + r.Intn(40) {
			c := int64(r.Intn(50001) - 40000)
			if c < 0 {
				out -= c
			} else if c > 0 {
				in++
			}
			fmt.Fprintf(&act, "Compte,%s,Magasin,,Courses,%s,0,Cleared\n", day(), euros(c))
		}
		rows, income, e := readActual([]byte(act.String()))
		if e != nil {
			t.Fatalf("cas %d, Actual : %v", it, e)
		}
		var sum int64
		for _, x := range rows {
			sum += int64(math.Round(x.Amount * 100))
		}
		if sum != out || income != in {
			t.Fatalf("cas %d, Actual : %d centimes et %d rentrées, attendu %d et %d", it, sum, income, out, in)
		}
	}
}

// Un montant illisible ou démesuré est refusé, jamais lu comme zéro.
func TestParseCents(t *testing.T) {
	for _, c := range []struct {
		in string
		v  int64
		ok bool
	}{
		{"12.34", 1234, true}, {"-0.5", -50, true}, {"999999999.99", 99999999999, true},
		{"1000000000", 0, false}, {"-1000000000", 0, false}, {"", 0, false}, {"douze", 0, false}, {"1e3", 0, false},
	} {
		if v, ok := parseCents(c.in); v != c.v || ok != c.ok {
			t.Errorf("parseCents(%q) = %d, %v ; attendu %d, %v", c.in, v, ok, c.v, c.ok)
		}
	}
}

// Une dépense importée tombe à midi : à minuit, un changement d'heure ou de fuseau la mettrait la veille.
func TestParseDayIsNoon(t *testing.T) {
	ts, ok := parseDay("2026-12-10")
	if got := time.Unix(ts, 0).Format("2006-01-02 15:04"); !ok || got != "2026-12-10 12:00" {
		t.Errorf("parseDay : %s, %v", got, ok)
	}
	if ts, ok := parseDay("10/12/2026"); ok || ts != 0 {
		t.Errorf("date mal écrite acceptée : %d", ts)
	}
}
