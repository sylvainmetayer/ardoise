package main

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCategoryGuesser(t *testing.T) {
	name := func(s string) *string { return &s }
	cats := []Label{{ID: 1, Name: name("Courses")}, {ID: 2, Name: name("Restaurant")}, {ID: 3, Name: name("Transport")}}
	bill := func(what string, cat int64) Bill { return Bill{What: what, CategoryID: cat} }
	guess := categoryGuesser([]Bill{
		bill("Carrefour", 1), bill("Carrefour drive", 1), bill("Marché", 1), bill("Marché", 2),
		bill("Pizza du soir", 2), bill("Pizza Mario", 2), bill("Train Paris", 3),
		bill("Cadeau Zoé", 0), bill("Pizza Mario", categoryReimburse), bill("Vieux truc", 99), bill("Vieux truc", 99), bill("", 1),
	}, cats)
	for what, want := range map[string]int64{ // négatif : proposée, mais à vérifier
		"carrefour":          1,  // même libellé, sans la casse
		"Carrefour 12/05":    -1, // un mot déjà rangé deux fois
		"PIZZA à emporter":   -2,
		"Marché":             0,  // une fois ici, une fois là : pas de proposition
		"Train Lyon":         0,  // un mot vu une seule fois ne prouve rien
		"Train Paris":        3,  // mais le libellé entier, oui
		"Restaurant du port": -2, // le nom de la catégorie est écrit
		"Cadeau Zoé":         0,
		"Vieux truc":         0, // catégorie retirée
		"":                   0,
	} {
		got, sure := guess(what)
		if !sure {
			got = -got
		}
		if got != want {
			t.Errorf("%q : catégorie %d, attendu %d", what, got, want)
		}
	}
}

// La page propose, n'écrit que ce qui est envoyé, et ne touche ni au déjà rangé ni aux remboursements.
func TestSortUnsorted(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, z, base := itoa(ms[0].ID), itoa(ms[1].ID), "/p/maison"
	cats, err := srv.st.Labels("maison", "categories", "a")
	if err != nil || len(cats) < 2 {
		t.Fatal(cats, err)
	}
	one, two := itoa(cats[0].ID), itoa(cats[1].ID)
	add := func(what, cat string) {
		alice.post(base+"/ajouter", url.Values{"amount": {"10"}, "what": {what}, "payer": {a}, "for": {a, z}, "date": {"2026-12-01"}, "cat": {cat}})
	}
	add("Primeur", one)
	add("Primeur", "0")
	add("Mystère", "0")
	add("Autre", "0")
	alice.post(base+"/rembourser", url.Values{"from": {z}, "to": {a}, "amount": {"5"}})
	ids := map[string]string{}
	for _, b := range allBills(t, srv, "maison") {
		if b.CategoryID == 0 {
			ids[b.What] = itoa(b.ID)
		} else {
			ids["rangé "+b.What] = itoa(b.ID)
		}
	}
	wants(t, alice.page(base), "Ranger par catégorie (3)")
	body := alice.page(base + "/ranger")
	wants(t, body, "3 dépenses sans catégorie.", `name="cat-`+ids["Primeur"]+`"`, `<option value="`+one+`" selected>`)
	if n := strings.Count(body, " selected>"); n != 1 {
		t.Errorf("%d propositions, attendu 1", n)
	}

	got := remindBox(t, srv)
	srv.st.SetProjectNtfy("maison", true)
	loc := alice.post(base+"/ranger", url.Values{"cat-" + ids["Primeur"]: {one}, "cat-" + ids["Mystère"]: {two}, "cat-" + ids["Autre"]: {""},
		"cat-" + ids["rangé Primeur"]: {two}, "cat-99999": {one}})
	if loc != base+"/ranger?ok=bulk" {
		t.Errorf("suite : %s", loc) // il en reste une
	}
	have := map[string]int64{}
	for _, b := range allBills(t, srv, "maison") {
		have[itoa(b.ID)] = b.CategoryID
	}
	for id, want := range map[string]int64{ids["Primeur"]: cats[0].ID, ids["Mystère"]: cats[1].ID, ids["Autre"]: 0, ids["rangé Primeur"]: cats[0].ID} {
		if have[id] != want {
			t.Errorf("dépense %s : catégorie %d, attendu %d", id, have[id], want)
		}
	}
	select {
	case m := <-got:
		if !strings.Contains(m, "2 dépenses") {
			t.Errorf("notification : %s", m)
		}
	case <-time.After(2 * time.Second):
		t.Error("aucune notification")
	}
	select {
	case m := <-got:
		t.Errorf("notification de trop : %s", m)
	case <-time.After(50 * time.Millisecond):
	}

	// Une catégorie d'ailleurs, ou rien de choisi : rien ne change.
	if loc := alice.post(base+"/ranger", url.Values{"cat-" + ids["Autre"]: {"99999"}}); loc != base+"/ranger?ok=sorted-none" {
		t.Errorf("catégorie inconnue : %s", loc)
	}
	if loc := alice.post(base+"/ranger", url.Values{"cat-" + ids["Autre"]: {one}}); loc != base+"?ok=bulk" {
		t.Errorf("fin : %s", loc)
	}
	wants(t, alice.page(base+"/ranger"), "Tout est rangé")
	if strings.Contains(alice.page(base), "Ranger par catégorie") {
		t.Error("lien affiché alors que tout est rangé")
	}
}

// L'appli (Ranger.kt) suit les mêmes règles : ranger.json lui donne des projets inventés et ce que le serveur y propose.
// Après un changement voulu : go test -run RangerAccord -accord
func TestRangerAccord(t *testing.T) {
	const file = "android/app/src/test/resources/ranger.json"
	type filed struct {
		What string `json:"what"`
		Cat  int64  `json:"cat"`
	}
	type asked struct {
		What string `json:"what"`
		Cat  int64  `json:"cat"`
		Sure bool   `json:"sure"`
	}
	type project struct {
		Categories []string `json:"categories"` // numérotées à partir de 1
		Bills      []filed  `json:"bills"`
		Asked      []asked  `json:"asked"`
	}
	r := rand.New(rand.NewSource(7))
	names := []string{"Courses", "Restaurant", "Transport", "Santé et beauté", "Café", "Maison"}
	vocab := []string{"Carrefour", "carrefour", "Marché", "MARCHÉ", "Pizza", "pizza", "train", "Train", "Paris", "chez", "les", "du", "Café", "santé", "l’hôtel", "n°12", "12/05", "3", "Été", "maison", "crêpes", "Ça", "restaurant", "🍕", ",", "Zoé"}
	label := func() string {
		w := make([]string, 1+r.Intn(3))
		for i := range w {
			w[i] = vocab[r.Intn(len(vocab))]
		}
		return strings.Repeat(" ", r.Intn(2)) + strings.Join(w, " ")
	}
	var projects []project
	for range 40 {
		p := project{Categories: names[:2+r.Intn(len(names)-1)]}
		var cats []Label
		for i := range p.Categories {
			cats = append(cats, Label{ID: int64(i + 1), Name: &p.Categories[i]})
		}
		var bills []Bill
		for range 5 + r.Intn(40) {
			b := filed{label(), int64(r.Intn(len(cats) + 1))}
			if r.Intn(2) == 0 {
				b.Cat = 1 + int64(len(b.What)%len(cats)) // assez de régularité pour que des mots se dégagent
			}
			if r.Intn(20) == 0 {
				b.Cat = []int64{categoryReimburse, 99}[r.Intn(2)]
			}
			p.Bills = append(p.Bills, b)
			bills = append(bills, Bill{What: b.What, CategoryID: b.Cat})
		}
		guess := categoryGuesser(bills, cats)
		for _, what := range append([]string{"", " "}, label(), label(), label(), label(), label(), label(), label(), label()) {
			cat, sure := guess(what)
			p.Asked = append(p.Asked, asked{what, cat, sure})
		}
		projects = append(projects, p)
	}
	got, err := json.Marshal(projects)
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *writeAccord {
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("les propositions du serveur ne correspondent plus à %s (%v) : si c'est voulu, go test -run RangerAccord -accord, et Ranger.kt doit suivre", file, err)
	}
}
