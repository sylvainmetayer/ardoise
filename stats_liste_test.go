package main

import (
	"html"
	"net/url"
	"regexp"
	"testing"
	"time"
)

// Une ligne de catégorie des statistiques mène à une liste qui donne le même total, aux bornes des dates près.
func TestStatsRowsOpenTheList(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.now = func() int64 { return at("2026-12-15") }
	base, z := "/p/maison", itoa(ms[1].ID)
	for _, name := range []string{"Courses", "Sport"} { // « Courses » existe déjà : deux catégories de même nom, donc pas de lien
		if err := srv.st.AddLabel("maison", "categories", Label{Name: &name}); err != nil {
			t.Fatal(err)
		}
	}
	cats, _ := srv.st.Labels("maison", "categories", "a")
	var courses, sport []int64
	for _, l := range cats {
		switch *l.Name {
		case "Sport":
			sport = append(sport, l.ID)
		case "Courses":
			courses = append(courses, l.ID)
		}
	}
	day := func(s string, h, m, sec int) int64 {
		d, _ := time.ParseInLocation("2006-01-02", s, time.Local)
		return d.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec)*time.Second).Unix()
	}
	add := func(ts int64, amount float64, cat int64) {
		b := &Bill{ProjectID: "maison", What: "x", Timestamp: ts, Amount: amount, PayerID: ms[0].ID, CategoryID: cat}
		if err := srv.st.SaveBill(b, []int64{ms[0].ID, ms[1].ID}); err != nil {
			t.Fatal(err)
		}
	}
	add(day("2026-01-01", 0, 0, 0), 1.01, sport[0])    // premier instant : dedans
	add(day("2026-12-15", 23, 59, 59), 2.02, sport[0]) // dernier instant du jour de fin : dedans
	add(day("2026-12-10", 12, 0, 0), 3.35, sport[0])
	add(day("2025-12-31", 23, 59, 59), 50, sport[0]) // veille : dehors
	add(day("2026-12-16", 0, 0, 0), 60, sport[0])    // lendemain : dehors
	add(day("2026-12-01", 12, 0, 0), 10.10, courses[0])
	add(day("2026-12-02", 12, 0, 0), 5.05, courses[1])
	add(day("2026-12-03", 12, 0, 0), 4.20, 0)
	add(day("2026-12-04", 12, 0, 0), 99, categoryReimburse)

	stats := html.UnescapeString(alice.page(base + "/stats?periode=annee"))
	rows := regexp.MustCompile(`<a href="([^"]+)">([^<]+)</a></span><span class="row-amount">([^<]+)</span>`).FindAllStringSubmatch(stats, -1)
	links := map[string][]string{}
	for _, r := range rows {
		links[r[2]] = r
	}
	if len(links) != 2 || links["Sport"] == nil || links["Sans catégorie"] == nil || links["Courses"] != nil {
		t.Fatalf("liens : %v", links)
	}
	wants(t, stats, "Courses</span><span class=\"row-amount\">"+money(15.15))
	for _, r := range links {
		list := html.UnescapeString(alice.page(r[1]))
		wants(t, list, ", "+r[3]+" en tout")
	}
	if got := links["Sport"][3]; got != money(6.38) {
		t.Errorf("Sport : %s", got)
	}
	wants(t, alice.page(links["Sport"][1]), "3 dépenses trouvées", `name="du" type="date" value="2026-01-01"`, `value="`+itoa(sport[0])+`" selected`)

	// Le filtre suit en mode sélection, et la modification de « toute la liste » ne touche que ces dépenses.
	sel := links["Sport"][1] + "&sel=1"
	wants(t, alice.page(sel), `name="du" value="2026-01-01"`, `name="au" value="2026-12-15"`, "Toutes les dépenses de la liste (3)")
	form := url.Values{"all": {"1"}, "cat": {itoa(sport[0])}, "du": {"2026-01-01"}, "au": {"2026-12-15"}, "to-payer": {z}}
	wants(t, alice.do("POST", base+"/lot", form).Body.String(), "3 dépenses seront modifiées.", `name="du" value="2026-01-01"`)
	form.Set("confirm", "1")
	form.Set("count", "3")
	alice.post(base+"/lot", form)
	moved := 0
	for _, b := range allBills(t, srv, "maison") {
		if b.PayerID == ms[1].ID {
			moved++
		}
		if b.Amount >= 50 && b.Amount < 99 && b.PayerID != ms[0].ID {
			t.Errorf("dépense hors dates modifiée : %v", b.Amount)
		}
	}
	if moved != 3 {
		t.Errorf("%d dépenses modifiées, 3 attendues (payeur %s)", moved, z)
	}
}
