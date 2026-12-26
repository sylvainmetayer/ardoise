package main

import (
	"html"
	"strings"
	"testing"
)

// Le bilan d'une année : total, mois et personnes face à la même période un an plus tôt.
// Remboursements et corbeille ne comptent pas ; l'année en cours s'arrête au jour d'aujourd'hui, l'an passé aussi.
func TestYearReview(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-03-10") }
	a, z := ms[0], ms[1]
	add := func(day string, amount float64, payer, cat int64, owers ...int64) {
		b := &Bill{ProjectID: "maison", What: "x", Timestamp: at(day), Amount: amount, PayerID: payer, CategoryID: cat}
		if err := srv.st.SaveBill(b, owers); err != nil {
			t.Fatal(err)
		}
	}
	add("2026-01-05", 100, a.ID, 0, a.ID, z.ID) // alice paie 100, chacun doit 50
	add("2026-03-02", 40, z.ID, 0, a.ID)        // Zoé paie 40, alice les doit
	add("2026-02-01", 999, a.ID, categoryReimburse, z.ID)
	add("2025-01-20", 60, z.ID, 0, a.ID, z.ID)
	add("2025-03-09", 20, a.ID, 0, a.ID)
	add("2025-03-11", 500, a.ID, 0, a.ID) // après le 10 mars : pas dans la même période
	add("2025-02-01", 999, a.ID, categoryReimburse, z.ID)
	add("2025-02-02", 777, a.ID, 0, a.ID)
	for _, b := range allBills(t, srv, "maison") {
		if b.Amount == 777 {
			if err := srv.st.DeleteBill("maison", b.ID, at("2026-03-10")); err != nil {
				t.Fatal(err)
			}
		}
	}
	page := func(q string) string { return html.UnescapeString(alice.page("/p/maison/stats?" + q)) }
	// 140 contre 80 : +75 %. Janvier 100 contre 60, mars 40 contre 20 ; février vide des deux côtés.
	body := page("periode=annee")
	wants(t, body, `<span class="board-fig">`+money(140), "Même période en 2025", money(80), "75 % de plus")
	wants(t, body, `<th scope="col" class="num">En 2025</th>`, `<th scope="row">janvier 2026</th><td class="num">`+money(100)+`</td><td class="num">`+money(60)+`</td>`,
		`<th scope="row">mars 2026</th><td class="num">`+money(40)+`</td><td class="num">`+money(20)+`</td>`)
	// Les mois d'avant l'année, vus dans le tableau : pas de comparaison, donc une case vide et non « 0 ».
	wants(t, body, `<th scope="row">décembre 2025</th><td class="num">`+money(0)+`</td><td class="num"></td>`)
	// Par personne : payé et dû, cette année puis l'an passé (alice 100 / 90, Zoé 40 / 50 ; avant : 20 / 50, 60 / 30).
	wants(t, page("periode=annee&vue=personnes"), "En 2025 : a payé "+money(20)+", sa part "+money(50), "En 2025 : a payé "+money(60)+", sa part "+money(30))
	// Une année entière se compare à l'année entière d'avant.
	wants(t, page("periode=2025"), `<span class="board-fig">`+money(580), "Même période en 2024", money(0))
	// Aucune année d'avant : pas de pourcentage, pas d'erreur.
	if body := page("periode=2025"); strings.Contains(body, "de plus") || strings.Contains(body, "de moins") {
		t.Error("un pourcentage sans année d'avant")
	}
}
