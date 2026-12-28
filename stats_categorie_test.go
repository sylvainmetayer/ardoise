package main

import (
	"html"
	"strings"
	"testing"
)

// ?cat= : les statistiques d'une seule catégorie, avec des liens qui la gardent.
func TestStatsOneCategory(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-12-15") }
	cats, _ := srv.st.Labels("maison", "categories", "a")
	c1, c2, c3 := cats[0], cats[1], cats[2]
	add := func(day string, amount float64, cat int64) {
		b := &Bill{ProjectID: "maison", What: "x", Timestamp: at(day), Amount: amount, PayerID: ms[0].ID, CategoryID: cat}
		if err := srv.st.SaveBill(b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	add("2026-10-03", 10, c1.ID)
	add("2026-12-03", 20, c1.ID)
	add("2026-12-04", 500, c2.ID)
	add("2026-12-05", 7, 0)
	add("2026-12-06", 99, 424242) // catégorie disparue : « Sans catégorie », comme dans le tableau
	add("2026-12-07", 1000, categoryReimburse)
	if err := srv.st.SetBudgets("maison", []int64{c1.ID, c2.ID}, map[int64]float64{c1.ID: 50, c2.ID: 600}); err != nil {
		t.Fatal(err)
	}

	page := func(q string) string { return html.UnescapeString(alice.page("/p/maison/stats?" + q)) }
	one := page("periode=12m&cat=" + itoa(c1.ID))
	wants(t, one, "octobre 2026 : "+money(10), "décembre 2026 : "+money(20), `<span class="board-fig">`+money(30), "Catégorie : "+*c1.Name,
		"cat="+itoa(c1.ID)+"&periode=12m&vue=personnes#detail", `href="/p/maison/stats?periode=12m"`, "sur "+money(50))
	if strings.Contains(one, money(500)) || strings.Contains(one, "sur "+money(600)) {
		t.Error("une autre catégorie compte encore")
	}
	if strings.Contains(one, `<option value="`+itoa(c3.ID)+`"`) {
		t.Error("une catégorie sans dépense est proposée")
	}
	wants(t, page("periode=12m&cat=none"), `<span class="board-fig">`+money(106), "Catégorie : Sans catégorie")
	// L'habitude d'une catégorie est la même seule ou dans le tableau : des mois comptés depuis le début du projet.
	add("2026-06-03", 1, c2.ID)
	add("2026-07-03", 1, c2.ID)
	usual := "d’habitude " + money(2) // 10 € en octobre, sur les cinq mois de juillet à novembre
	wants(t, page("periode=mois"), usual)
	wants(t, page("periode=mois&cat="+itoa(c1.ID)), usual, `mois d’avant)</span><span class="num">`+money(2))
	add("2026-11-03", -2, c2.ID) // le total de toutes les catégories reste celui d'avant, sous 12 mois
	// Une catégorie inconnue, sans dépense, ou celle des remboursements : toutes.
	for _, bad := range []string{"999999", "x", itoa(c3.ID), itoa(categoryReimburse), ""} {
		if body := page("periode=12m&cat=" + bad); strings.Contains(body, "Catégorie : ") || !strings.Contains(body, `<span class="board-fig">`+money(636)) {
			t.Errorf("cat=%q devrait montrer toutes les catégories", bad)
		}
	}
}

// Un projet dont tous les montants sont négatifs (import, MoneyBuster) garde des barres vides, pas une largeur absurde.
func TestStatsToutNegatif(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader = "Remote-User"
	alice := browser{t, srv.routes(), "alice"}
	csv := "what,bill_type,amount,currency,date,payer_name,payer_weight,owers\nAvoir,Expense,-12.5,EUR,2026-09-05,Ana,1.0,\"Ana, Bob\"\n"
	if rec := alice.uploadFile("Avoir.csv", csv); rec.Code != 303 {
		t.Fatalf("import : %d", rec.Code)
	}
	body := html.UnescapeString(alice.page("/p/avoir/stats?periode=tout&vue=personnes"))
	if !strings.Contains(body, money(-12.5)) || strings.Contains(body, `width="-`) {
		t.Errorf("stats d'un projet tout négatif :\n%s", body)
	}
}
