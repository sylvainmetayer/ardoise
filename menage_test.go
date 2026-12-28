package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Une traduction dont plus rien ne se sert est retirée avec le texte qu'elle traduisait.
func TestNoUnusedTranslation(t *testing.T) {
	var used strings.Builder
	for _, glob := range []string{"*.go", "templates/*.html"} {
		files, _ := filepath.Glob(glob)
		for _, f := range files {
			if f == "i18n.go" || strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			used.Write(b)
		}
	}
	src := used.String()
	i18n, err := os.ReadFile("i18n.go")
	if err != nil {
		t.Fatal(err)
	}
	for fr := range en {
		// Les textes propres à i18n.go y paraissent aussi hors de la table.
		if !strings.Contains(src, fr) && !strings.Contains(src, strings.ReplaceAll(fr, "\n", `\n`)) && strings.Count(string(i18n), `"`+fr+`"`) < 2 {
			t.Errorf("%q n'est plus utilisé", fr)
		}
	}
}

// MoneyBuster modifie une personne : nom, couleur, parts, compte lié, puis désactivation.
func TestMoneyBusterEditsMember(t *testing.T) {
	srv, c := setup(t)
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"coloc"}, "name": {"Coloc"}})
	base := ocsBase + "/projects/coloc"
	ids := map[string]string{}
	for _, n := range []string{"Ana", "Bob"} {
		c.ok("POST", base+"/members", url.Values{"name": {n}})
	}
	ms, err := srv.st.Members("coloc", 0)
	if err != nil || len(ms) != 2 {
		t.Fatalf("%d personnes, %v", len(ms), err)
	}
	for _, m := range ms {
		ids[m.Name] = itoa(m.ID)
	}
	bob := base + "/members/" + ids["Bob"]
	for _, bad := range []url.Values{{"name": {""}}, {"name": {"a/b"}}, {"name": {"Ana"}}, {"color": {"rouge"}}, {"weight": {"0"}}, {"weight": {"-1"}}} {
		if code, _ := c.call("PUT", bob, bad); code != 400 {
			t.Errorf("%v : code %d, attendu 400", bad, code)
		}
	}
	if code, _ := c.call("PUT", base+"/members/999999", url.Values{"name": {"X"}}); code != 400 {
		t.Errorf("personne inconnue : code %d", code)
	}
	c.ok("PUT", bob, url.Values{"name": {"Robert"}, "color": {"#112233"}, "weight": {"2"}, "userId": {"bob"}})
	var id int64
	for _, m := range ms {
		if m.Name == "Bob" {
			id = m.ID
		}
	}
	m, err := srv.st.Member("coloc", id)
	if err != nil || m.Name != "Robert" || m.Weight != 2 || m.Color == nil || *m.Color != "#112233" || m.UserID == nil || *m.UserID != "bob" {
		t.Fatalf("après modification : %+v, %v", m, err)
	}
	c.ok("PUT", bob, url.Values{"color": {""}, "userId": {""}})
	if m, _ = srv.st.Member("coloc", id); m.Color != nil || m.UserID != nil || m.Name != "Robert" {
		t.Errorf("couleur et compte retirés : %+v", m)
	}

	// Sans dépense, désactiver supprime ; avec une dépense, la personne reste, désactivée.
	c.ok("POST", base+"/bills", url.Values{"what": {"Pain"}, "amount": {"2"}, "payer": {ids["Ana"]}, "payedFor": {ids["Ana"]}, "timestamp": {"1000"}, "repeat": {"n"}})
	c.ok("PUT", bob, url.Values{"activated": {"0"}})
	c.ok("PUT", base+"/members/"+ids["Ana"], url.Values{"activated": {"0"}})
	if ms, _ = srv.st.Members("coloc", 0); len(ms) != 1 || ms[0].Name != "Ana" || ms[0].Activated {
		t.Errorf("après désactivation : %+v", ms)
	}
}

// Catégories classées par usage (u) ou par dépense la plus récente (r), celles qui ne servent pas à la fin.
func TestLabelsSortedByUse(t *testing.T) {
	srv, _ := setup(t)
	if err := srv.st.SaveProject(&Project{ID: "coloc", Name: "Coloc"}, true); err != nil {
		t.Fatal(err)
	}
	m := Member{ProjectID: "coloc", Name: "Ana", Weight: 1, Activated: true}
	if err := srv.st.SaveMember(&m); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"rare", "jamais", "souvent"} {
		if err := srv.st.AddLabel("coloc", "categories", Label{Name: &n}); err != nil {
			t.Fatal(err)
		}
	}
	names := func(sort string) string {
		ls, err := srv.st.Labels("coloc", "categories", sort)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(ls))
		for _, l := range ls {
			out[l.Order] = *l.Name
		}
		return strings.Join(out, " ")
	}
	ls, _ := srv.st.Labels("coloc", "categories", "")
	for i, ts := range []int64{10, 20, 90} { // deux « souvent », puis un « rare » plus récent
		cat := ls[2].ID
		if i == 2 {
			cat = ls[0].ID
		}
		if err := srv.st.SaveBill(&Bill{ProjectID: "coloc", What: "x", Amount: 1, Timestamp: ts, PayerID: m.ID, CategoryID: cat, Repeat: "n"}, []int64{m.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if u, r := names("u"), names("r"); u != "souvent rare jamais" || r != "rare souvent jamais" {
		t.Errorf("par usage : %q, par date : %q", u, r)
	}
	if _, err := srv.st.Labels("coloc", "members", ""); err == nil {
		t.Error("une autre table est acceptée")
	}
}

// « C'est moi » relie une personne au compte, une seule fois de chaque côté.
func TestClaimMemberOnce(t *testing.T) {
	srv, alice, _ := petiteSetup(t)
	ms, _ := srv.st.Members("maison", 0)
	var free []Member
	linked := false
	for _, m := range ms {
		if m.UserID == nil {
			free = append(free, m)
		} else if *m.UserID == "alice" {
			linked = true
			m.UserID = nil
			if err := srv.st.SaveMember(&m); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(free) < 1 {
		t.Fatalf("aucune personne libre (alice reliée : %v)", linked)
	}
	claim := func(id int64) int {
		return alice.do("POST", "/p/maison/moi", url.Values{"id": {itoa(id)}}).Code
	}
	if code := claim(free[0].ID); code != 303 {
		t.Fatalf("lien : code %d", code)
	}
	if m, _ := srv.st.Member("maison", free[0].ID); m.UserID == nil || *m.UserID != "alice" {
		t.Errorf("pas reliée : %+v", m)
	}
	for _, m := range ms {
		if code := claim(m.ID); code != 422 {
			t.Errorf("%s, alors que le compte est déjà relié : code %d", m.Name, code)
		}
	}
}
