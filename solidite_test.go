package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestLimiterKeys(t *testing.T) {
	same := [][2]string{
		{"2001:db8:1:2:aaaa::1", "2001:db8:1:2:bbbb::2"},
		{"::ffff:192.0.2.7", "192.0.2.7"},
		{"fe80::1%eth0", "fe80::2"},
	}
	for _, p := range same {
		if limitKey(p[0]) != limitKey(p[1]) {
			t.Errorf("%s et %s devraient partager le compteur (%s, %s)", p[0], p[1], limitKey(p[0]), limitKey(p[1]))
		}
	}
	diff := [][2]string{
		{"2001:db8:1:2::1", "2001:db8:1:3::1"},
		{"192.0.2.7", "192.0.2.8"},
	}
	for _, p := range diff {
		if limitKey(p[0]) == limitKey(p[1]) {
			t.Errorf("%s et %s ne devraient pas partager le compteur", p[0], p[1])
		}
	}
	if limitKey("192.0.2.7") != "192.0.2.7" || limitKey("pas une adresse") != "pas une adresse" {
		t.Error("IPv4 et chaîne inconnue doivent rester telles quelles")
	}
	l := &limiter{hits: map[string][]int64{}}
	for i := 0; i < maxFails; i++ {
		l.fail("2001:db8:1:2:"+itoa(int64(i+1))+"::1", 100)
	}
	if !l.blocked("2001:db8:1:2:ffff::9", 101) {
		t.Error("les échecs d'un même /64 doivent bloquer tout le /64")
	}
	if l.blocked("2001:db8:1:3::1", 101) {
		t.Error("un autre /64 ne doit pas être bloqué")
	}
	// Table pleine : un balayage ne vide pas les compteurs en cours.
	for i := 0; len(l.hits) < maxTracked; i++ {
		l.hits["x"+itoa(int64(i))] = []int64{100}
	}
	l.fail("203.0.113.9", 101)
	if !l.blocked("2001:db8:1:2::1", 101) {
		t.Error("table pleine : le compteur d'une plage bloquée a été perdu")
	}
	if _, ok := l.hits["203.0.113.9"]; !ok || len(l.hits) != maxTracked {
		t.Error("table pleine : la nouvelle plage prend la place d'une plage non bloquée")
	}
}

func TestGuestAPIJournalNamesPerson(t *testing.T) {
	srv, c := setup(t)
	edit, _, ana, bob := mbProject(t, srv, c) // le lien « edit » est rattaché à Bob
	code, body := raw(c.h, "POST", ocsBase+"/public/projects/"+edit+"/no-pass/bills",
		url.Values{"what": {"Pain"}, "amount": {"3"}, "payer": {itoa(bob)}, "payedFor": {itoa(ana) + "," + itoa(bob)}, "date": {"2026-12-01"}, "repeat": {"n"}}, "", "")
	if code != 200 {
		t.Fatalf("création : %d %s", code, body)
	}
	// Un lien sans personne : son libellé ; sans libellé : « invité ».
	if err := srv.st.NewLink("trip", "Voisine", levelParticipant, nil); err != nil {
		t.Fatal(err)
	}
	if err := srv.st.NewLink("trip", "", levelParticipant, nil); err != nil {
		t.Fatal(err)
	}
	links, _ := srv.st.Links("trip")
	for _, l := range links[3:] {
		raw(c.h, "POST", ocsBase+"/public/projects/"+l.Token+"/no-pass/bills",
			url.Values{"what": {"Eau"}, "amount": {"1"}, "payer": {itoa(ana)}, "payedFor": {itoa(ana)}, "date": {"2026-12-01"}, "repeat": {"n"}}, "", "")
	}
	j, _ := srv.st.Journal("trip", 10)
	var got []string
	for _, e := range j {
		got = append(got, e.Actor)
		if strings.Contains(e.Actor, edit) {
			t.Error("jeton dans le journal")
		}
	}
	want := []string{"invité", "Voisine (invité)", "Bob (invité)"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("acteurs %v, attendu %v", got, want)
	}
}

func multipartBody(t *testing.T, name string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func (b browser) upload(data []byte) *httptest.ResponseRecorder {
	b.t.Helper()
	body, ct := multipartBody(b.t, "p.json", data)
	req := httptest.NewRequest("POST", "/projets/importer", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Remote-User", b.user)
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec
}

func TestProjectExportImportRoundTrip(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	h := srv.routes()
	alice, bob := browser{t, h, "alice"}, browser{t, h, "bob"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	alice.post("/p/maison/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"2"}, "activated": {"1"}})
	ms, _ := srv.st.Members("maison", 0)
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	if ms[0].Name != "alice" {
		a, z = z, a
	}
	alice.post("/p/maison/ajouter", url.Values{"what": {"Loyer"}, "amount": {"900"}, "payer": {a}, "for": {a, z}, "date": {"2026-09-05"}, "comment": {"septembre"}})
	alice.post("/p/maison/ajouter", url.Values{"what": {"Courses"}, "amount": {"40,5"}, "payer": {z}, "for": {a, z}, "date": {"2026-09-06"}})
	bills, _ := srv.st.Bills("maison", BillFilter{})
	if len(bills) != 2 {
		t.Fatalf("%d dépenses", len(bills))
	}
	alice.post("/p/maison/d/"+itoa(bills[1].ID)+"/supprimer", nil) // corbeille
	srv.st.AddJournal("maison", 1, "alice", "linkadd", "x", 0)
	srv.st.NewLink("maison", "Zoé", levelParticipant, &ms[1].ID)
	links, _ := srv.st.Links("maison")

	// Un non-admin (et un inconnu) n'exporte pas.
	srv.st.EnsureUser("bob")
	srv.st.SetUserShare("maison", "bob", levelParticipant)
	if rec := bob.do("GET", "/p/maison/export.json", nil); rec.Code != http.StatusForbidden {
		t.Errorf("export par un non-admin : %d", rec.Code)
	}
	if rec := (browser{t, h, "carol"}).do("GET", "/p/maison/export.json", nil); rec.Code != http.StatusNotFound {
		t.Errorf("export par un inconnu : %d", rec.Code)
	}
	wants(t, alice.page("/p/maison/reglages/projet"), "/p/maison/export.json")

	rec := alice.do("GET", "/p/maison/export.json", nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export : %d", rec.Code)
	}
	data := rec.Body.Bytes()
	for _, secret := range []string{links[0].Token, "token", "password", "hash", "shares"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("l'export contient %q", secret)
		}
	}
	var f projectFile
	if err := json.Unmarshal(data, &f); err != nil || f.Format != "ardoise-project" || f.Version != 1 || len(f.Bills) != 2 {
		t.Fatalf("export illisible : %v %s", err, data)
	}

	if rec := bob.upload(data); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	if loc := alice.upload(data).Header().Get("Location"); loc != "/p/maison-3/reglages?ok=imported" {
		t.Errorf("identifiant pris : %q", loc)
	}
	// Chaque projet importé appartient à qui l'a importé ; le premier n'a pas bougé.
	if lvl, _ := srv.st.AccessLevel("bob", "maison-2"); lvl != levelAdmin {
		t.Errorf("bob n'est pas propriétaire de maison-2 : %d", lvl)
	}
	if lvl, _ := srv.st.AccessLevel("alice", "maison-2"); lvl != 0 {
		t.Errorf("alice voit le projet de bob : %d", lvl)
	}
	if lvl, _ := srv.st.AccessLevel("bob", "maison"); lvl != levelParticipant {
		t.Error("le projet d'origine a changé")
	}
	if l, _ := srv.st.Links("maison-2"); len(l) != 0 {
		t.Error("liens d'invité importés")
	}
	sum := func(pid string) (map[string]float64, int) {
		bal, members, err := srv.balances(pid)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, m := range members {
			out[m.Name] = bal[m.ID]
		}
		all, _ := srv.st.Bills(pid, BillFilter{})
		return out, len(all)
	}
	b1, n1 := sum("maison")
	b2, n2 := sum("maison-2")
	if n1 != n2 || len(b1) != len(b2) || b1["Zoé"] != b2["Zoé"] || b1["alice"] != b2["alice"] || b1["Zoé"] == 0 {
		t.Errorf("soldes %v/%d contre %v/%d", b1, n1, b2, n2)
	}
	one := int64(1)
	if tr, _ := srv.st.Bills("maison-2", BillFilter{Deleted: &one}); len(tr) != 1 {
		t.Errorf("corbeille importée : %d", len(tr))
	}
	// Le compte « alice » d'un membre n'est gardé que pour l'importeuse.
	m2, _ := srv.st.Members("maison-2", 0)
	for _, m := range m2 {
		if m.UserID != nil && *m.UserID != "alice" {
			t.Errorf("compte étranger gardé : %s", *m.UserID)
		}
	}
}

func TestProjectImportRefusals(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	good := `{"format":"ardoise-project","version":1,"project":{"name":"X"},"members":[{"id":1,"name":"A","weight":1,"activated":true}],` +
		`"categories":[],"payment_modes":[],"bills":[{"id":1,"what":"w","amount":1,"timestamp":1,"payer_id":1,"owers":[1],"category_id":0,"payment_mode_id":0}]}`
	cases := map[string]string{
		"pas du json":            `nope`,
		"autre format":           strings.Replace(good, "ardoise-project", "autre", 1),
		"autre version":          strings.Replace(good, `"version":1`, `"version":2`, 1),
		"payeur inconnu":         strings.Replace(good, `"payer_id":1`, `"payer_id":9`, 1),
		"bénéficiaire":           strings.Replace(good, `"owers":[1]`, `"owers":[1,9]`, 1),
		"bénéficiaire en double": strings.Replace(good, `"owers":[1]`, `"owers":[1,1]`, 1),
		"montant infini":         strings.Replace(good, `"amount":1`, `"amount":1e999`, 1),
		"montant énorme":         strings.Replace(good, `"amount":1`, `"amount":1e12`, 1),
		"champ inconnu":          strings.Replace(good, `"bills"`, `"shares":[],"bills"`, 1),
		"données en trop":        good + good,
		"nom vide":               strings.Replace(good, `"name":"X"`, `"name":" "`, 1),
		"libellé trop long":      strings.Replace(good, `"what":"w"`, `"what":"`+strings.Repeat("a", 5001)+`"`, 1),
		"répétition":             strings.Replace(good, `"category_id":0`, `"category_id":0,"repeat":"zz"`, 1),
	}
	for name, body := range cases {
		if rec := alice.upload([]byte(body)); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s : code %d", name, rec.Code)
		}
	}
	// Une catégorie inconnue (MoneyBuster en enregistre sans vérifier) n'empêche pas de réimporter son propre export.
	if rec := alice.upload([]byte(strings.Replace(good, `"category_id":0`, `"category_id":5`, 1))); rec.Code != http.StatusSeeOther {
		t.Fatalf("fichier valide : %d %s", rec.Code, rec.Body)
	}
	// Trop gros : refusé, rien de créé en plus.
	big := []byte(good[:len(good)-2] + `,"pad":"` + strings.Repeat("a", importMax+10) + `"}`)
	if rec := alice.upload(big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("fichier trop gros : %d", rec.Code)
	}
	huge := make([]byte, importMax+importSlack+10)
	if rec := alice.upload(huge); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("corps trop gros : %d", rec.Code)
	}
	if ids, _ := srv.st.ProjectIDsOf("alice"); len(ids) != 1 {
		t.Errorf("%d projets après les refus, attendu 1", len(ids))
	}
	// Même protection cross-origin que les autres POST.
	body, ct := multipartBody(t, "p.json", []byte(good))
	req := httptest.NewRequest("POST", "/projets/importer", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST cross-origin : %d", rec.Code)
	}
}

// Les phrases de refus de l'import ont leur traduction anglaise.
func TestImportMessagesTranslated(t *testing.T) {
	for _, file := range []string{"project_export.go", "csv_import.go"} {
		src, _ := os.ReadFile(file)
		for _, m := range regexp.MustCompile(`bad\(\s*"((?:[^"\\]|\\.)*)"`).FindAllStringSubmatch(string(src), -1) {
			if _, ok := en[m[1]]; !ok {
				t.Errorf("pas de traduction anglaise pour %q", m[1])
			}
		}
	}
	if _, ok := en["Export invalide, à corriger près de : %s"]; !ok {
		t.Error("traduction manquante")
	}
}

// Les plafonds par catégorie suivent l'export ; un plafond invalide refuse tout l'import.
func TestProjectBudgetsRoundTrip(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	alice.post("/projets", url.Values{"name": {"Maison"}})
	for _, n := range []string{"Courses", "Loisirs"} {
		if err := srv.st.AddLabel("maison", "categories", Label{Name: &n}); err != nil {
			t.Fatal(err)
		}
	}
	cats, _ := srv.st.Labels("maison", "categories", "a")
	if err := srv.st.SetBudgets("maison", []int64{cats[0].ID}, map[int64]float64{cats[0].ID: 120.5}); err != nil {
		t.Fatal(err)
	}
	data := alice.do("GET", "/p/maison/export.json", nil).Body.Bytes()
	if rec := alice.upload(data); rec.Code != http.StatusSeeOther {
		t.Fatalf("import : %d %s", rec.Code, rec.Body)
	}
	got, _ := srv.st.Budgets("maison-2")
	newCats, _ := srv.st.Labels("maison-2", "categories", "a")
	if len(got) != 1 || got[newCats[0].ID] != 120.5 {
		t.Fatalf("plafonds importés : %v (catégories %v)", got, newCats)
	}
	var f projectFile
	json.Unmarshal(data, &f)
	var raw map[string]any
	json.Unmarshal(data, &raw)
	for name, caps := range map[string]string{
		"catégorie inconnue": `[{"category_id":99,"amount":5}]`,
		"négatif":            `[{"category_id":ID,"amount":-1}]`,
		"énorme":             `[{"category_id":ID,"amount":1e9}]`,
		"doublon":            `[{"category_id":ID,"amount":1},{"category_id":ID,"amount":2}]`,
	} {
		c := strings.ReplaceAll(caps, "ID", itoa(f.Categories[0].ID))
		var list any
		json.Unmarshal([]byte(c), &list)
		raw["budgets"] = list
		bad, _ := json.Marshal(raw)
		if rec := alice.upload(bad); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s : code %d", name, rec.Code)
		}
	}
	if ids, _ := srv.st.ProjectIDsOf("alice"); len(ids) != 2 {
		t.Errorf("%d projets, attendu 2 (rien créé par les refus)", len(ids))
	}
	// Un fichier sans le champ reste valide.
	delete(raw, "budgets")
	old, _ := json.Marshal(raw)
	if rec := alice.upload(old); rec.Code != http.StatusSeeOther {
		t.Errorf("fichier sans plafonds : %d", rec.Code)
	}
}

// Table pleine : la plage la plus ancienne cède sa place, la nouvelle venue est comptée (et donc bloquée à son tour).
func TestLimiterEvictsOldestWhenFull(t *testing.T) {
	l := &limiter{hits: map[string][]int64{"vieille": {50}}}
	for i := 1; i < maxTracked; i++ {
		l.hits["x"+itoa(int64(i))] = []int64{100}
	}
	for i := 0; i < maxFails; i++ {
		l.fail("192.0.2.1", 101)
	}
	if !l.blocked("192.0.2.1", 101) || len(l.hits) != maxTracked {
		t.Errorf("nouvelle plage non comptée, ou table à %d", len(l.hits))
	}
	if _, kept := l.hits["vieille"]; kept {
		t.Error("la plus ancienne devait céder sa place")
	}
}

func TestBudgetPctSharedRule(t *testing.T) {
	for _, c := range []struct {
		spent, limit float64
		want         int
	}{{0, 100, 0}, {79.99, 100, 79}, {80, 100, 80}, {0.1 + 0.2 + 79.7, 100, 80}, {99.99, 100, 99}, {100, 100, 100}, {250, 100, 100}, {1, 0, 100}, {0, 0, 0}} {
		if got := budgetPct(c.spent, c.limit); got != c.want {
			t.Errorf("budgetPct(%v, %v) = %d, attendu %d", c.spent, c.limit, got, c.want)
		}
	}
}
