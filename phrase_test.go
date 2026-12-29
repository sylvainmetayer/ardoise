package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var phraseCases = []struct {
	in     string
	amount float64 // 0 : pas trouvé
	what   string
	date   string // vide : pas dit
	payer  int64
	owers  string
}{
	{"32 courses hier", 32, "Courses", "2026-12-28", 0, ""},
	{"Courses 32,50 € avant-hier", 32.5, "Courses", "2026-12-27", 0, ""},
	{"32 euros 50 de courses hier soir", 32.5, "Courses", "2026-12-28", 0, ""},
	{"J’ai payé 12€80 à la boulangerie ce matin", 12.8, "Boulangerie", "2026-12-29", 0, ""},
	{"80 centimes de pain", 0.8, "Pain", "", 0, ""},
	{"1 234,56 € loyer le 1er", 1234.56, "Loyer", "2026-12-01", 0, ""},
	{"1 200 loyer", 1200, "Loyer", "", 0, ""},
	{"2 pizzas 18 €", 18, "2 pizzas", "", 0, ""},
	{"2 pizzas 18", 0, "2 pizzas 18", "", 0, ""},
	{"32 50 courses", 0, "32 50 courses", "", 0, ""},
	{"essence", 0, "Essence", "", 0, ""},
	{"45", 45, "", "", 0, ""},
	{"0 courses", 0, "0 courses", "", 0, ""},
	{"12,50+8 resto", 0, "12,50+8 resto", "", 0, ""},
	{"resto 40 samedi", 40, "Resto", "2026-12-26", 0, ""},
	{"resto 40 mardi", 40, "Resto", "2026-12-22", 0, ""},
	{"resto 40 dimanche dernier", 40, "Resto", "2026-12-27", 0, ""},
	{"resto 40 le 24", 40, "Resto", "2026-12-24", 0, ""},
	{"resto 40 le 30", 40, "Resto", "2026-11-30", 0, ""},
	{"resto 40 le 31", 40, "Resto", "2026-10-31", 0, ""},
	{"resto 40 le 31 décembre", 40, "Resto", "2025-12-31", 0, ""},
	{"resto 40 le dimanche 15 août", 40, "Resto", "2026-08-15", 0, ""},
	{"resto 40 le 29 février", 40, "Resto", "2024-02-29", 0, ""},
	{"resto 40 24/12", 40, "Resto", "2026-12-24", 0, ""},
	{"resto 40 le 3/1/26", 40, "Resto", "2026-01-03", 0, ""},
	{"resto 40 31/02", 40, "Resto 31/02", "", 0, ""},
	{"1/2 baguette 0,60", 0.6, "1/2 baguette", "", 0, ""},
	{"resto 40 il y a 3 jours", 40, "Resto", "2026-12-26", 0, ""},
	{"resto 40 il y a une semaine", 40, "Resto", "2026-12-22", 0, ""},
	{"ce livre 9", 9, "Ce livre", "", 0, ""},
	{"32 courses payées par zoe", 32, "Courses", "", 2, ""},
	{"Zoé a payé 32 de courses", 32, "Courses", "", 2, ""},
	{"18,50 resto avec Zoé", 18.5, "Resto", "", 0, "1,2"},
	{"18,50 resto avec Zoé payé par Jean", 18.5, "Resto", "", 3, "2,3"},
	{"cadeau 20 pour Jean-Paul, Zoé et moi", 20, "Cadeau", "", 0, "1,2,4"},
	{"cadeau 20 pour Jean", 20, "Cadeau", "", 0, "3"},
	{"20 croquettes pour le chat", 20, "Croquettes pour le chat", "", 0, ""},
	{"20 pizza pour tout le monde", 20, "Pizza", "", 0, ""},
	{"péage par Alicante 12", 12, "Péage par Alicante", "", 0, ""},
	{"le 12,50 pizza", 12.5, "Le pizza", "", 0, ""},
	{"resto 40 € le 24.12", 40, "Resto le 24.12", "", 0, ""},
	{"32 € 50 courses", 0, "32 € 50 courses", "", 0, ""},
	{"32 euros et demi", 0, "32 euros et demi", "", 0, ""},
	{"courses 20 € et 5 € de pain", 0, "Courses 20 € et 5 € de pain", "", 0, ""},
	{"2 x 15 € cinéma", 0, "2 x 15 € cinéma", "", 0, ""},
	{"3 fois 12 euros", 0, "3 fois 12 euros", "", 0, ""},
	{"15 € chacun resto avec Zoé", 0, "15 € chacun resto", "", 0, "1,2"},
	{"32 € 2 pizzas", 32, "2 pizzas", "", 0, ""},
	{"Zoé a payé le resto 40", 40, "Le resto", "", 2, ""},
	{"resto 40 € 15 août 25", 0, "Resto 40 € 15 août 25", "", 0, ""},
	{"resto 15 août 25", 25, "Resto", "2026-08-15", 0, ""},
	{"ciné pour 4", 0, "Ciné pour 4", "", 0, ""},
	{"2 menus McDo", 0, "2 menus McDo", "", 0, ""},
	{"forfait 100 go", 0, "Forfait 100 go", "", 0, ""},
	{"20 resto pas pour Zoé", 20, "Resto pas pour Zoé", "", 0, ""},
	{"20 resto pour Jean, Chloé et Zoé", 20, "Resto pour Jean, Chloé et Zoé", "", 0, ""},
	{"20 resto avec Jean et Chloé", 20, "Resto avec Jean et Chloé", "", 0, ""},
	{"20 cadeau pour Zoé Martin", 20, "Cadeau pour Zoé Martin", "", 0, ""},
	{"cadeau pour Zoé, 20 €", 20, "Cadeau", "", 0, "2"},
	{"20 resto avec Zoé à Bordeaux", 20, "Resto à Bordeaux", "", 0, "1,2"},
	{"20 courses payé à moitié par Zoé", 20, "Courses payé à moitié par Zoé", "", 0, ""},
	{"20 courses payé par Zoé et Jean", 20, "Courses payé par Zoé et Jean", "", 0, ""},
	{"resto 40 € jeudi prochain", 40, "Resto jeudi prochain", "", 0, ""},
	{"resto 40 € le 3 du mois dernier", 40, "Resto le 3 du mois dernier", "", 0, ""},
	{"galette 8 mardi gras", 8, "Galette mardi gras", "", 0, ""},
	{"lot de 6 mars 3 €", 3, "Lot de 6 mars", "", 0, ""},
	{"La Poste 5,10", 5.1, "La Poste", "", 0, ""},
	{"32 groceries yesterday paid by Alice", 32, "Groceries", "2026-12-28", 1, ""},
	{"😀 32 œufs hier", 32, "😀 œufs", "2026-12-28", 0, ""},
	{"", 0, "", "", 0, ""},
	{strings.Repeat("é", 2000), 0, "É" + strings.Repeat("é", phraseMax-1), "", 0, ""},
}

func TestPhrase(t *testing.T) {
	now := time.Date(2026, 12, 29, 16, 0, 0, 0, time.Local) // un mardi
	members := []Member{{ID: 1, Name: "Alice"}, {ID: 2, Name: "Zoé"}, {ID: 3, Name: "Jean"}, {ID: 4, Name: "Jean-Paul"}}
	for _, c := range phraseCases {
		x := newText(c.in)
		date := ""
		if d, ok := x.date(now); ok {
			date = d.Format("2006-01-02")
		}
		payer, set := x.people(members, 1)
		amount, ok := x.amount()
		owers := ""
		for _, m := range members {
			if set[m.ID] {
				owers = strings.TrimPrefix(owers+","+itoa(m.ID), ",")
			}
		}
		if what := x.label(); ok != (c.amount != 0) || ok && amount != c.amount || what != c.what || date != c.date || payer != c.payer || owers != c.owers {
			t.Errorf("%q : %v %v %q %q payeur %d pour %q", c.in, amount, ok, what, date, payer, owers)
		}
	}
	// Deux personnes du même nom, ou personne de connecté : rien n'est deviné.
	x := newText("20 resto avec Bob")
	if p, o := x.people([]Member{{ID: 1, Name: "Bob"}, {ID: 2, Name: "bob"}}, 1); p != 0 || o != nil {
		t.Errorf("homonymes : %d %v", p, o)
	}
	x = newText("20 resto avec Bob")
	if p, o := x.people([]Member{{ID: 1, Name: "Bob"}}, 0); p != 0 || o != nil || x.label() != "20 resto avec Bob" {
		t.Errorf("sans payeur : %d %v", p, o)
	}
}

// L'appli lit la phrase elle-même (Phrase.kt) : phrases.json lui donne ce que le serveur lit, sur les cas ci-dessus et sur
// des phrases tirées au sort. Après un changement voulu d'une règle : go test -run AccordPhrases -accord
func TestAccordPhrases(t *testing.T) {
	const file = "android/app/src/test/resources/phrases.json"
	type read struct {
		In     string   `json:"in"`
		Today  string   `json:"today"`
		Me     int64    `json:"me"`
		What   string   `json:"what"`
		Amount *float64 `json:"amount,omitempty"`
		Date   string   `json:"date,omitempty"`
		Payer  int64    `json:"payer,omitempty"`
		Owers  []int64  `json:"owers,omitempty"`
	}
	f := struct {
		Names []string `json:"names"`
		Cases []read   `json:"cases"`
	}{Names: []string{"Alice", "Zoé", "Jean", "Jean-Paul", "Bob", "bob", "D’Arc (Élo)", "Moi Aussi"}}
	var members []Member
	for i, n := range f.Names {
		members = append(members, Member{ID: int64(i + 1), Name: n})
	}
	add := func(in string, today time.Time, me int64) {
		in = strings.TrimSpace(in)
		p := readPhrase(newText(in), members, me, today)
		c := read{In: in, Today: today.Format("2006-01-02"), Me: me, What: p.What, Amount: p.Amount, Payer: p.Payer, Owers: slices.Sorted(maps.Keys(p.Owers))}
		if p.Day != nil {
			c.Date = p.Day.Format("2006-01-02")
		}
		f.Cases = append(f.Cases, c)
	}
	start := time.Date(2026, 12, 29, 0, 0, 0, 0, time.Local)
	for _, c := range phraseCases {
		add(c.in, start, 1)
	}
	parts := [][]string{
		{"18,50", "18.5", "1 234,56 €", "12€80", "40 euros", "32 euros et 50 centimes", "7 eur", "80 centimes", "2 x 15 €", "3 pizzas", "12 % de 5", "1000000000", "0", "5,", "(9 €)", "20\u00a0€", "le 12", "15 chacun", "٣"},
		{"hier", "avant-hier soir", "avant hier", "ce midi", "ce", "Aujourd’hui", "il y a 2 semaines", "il y a trois jours", "samedi", "le lundi dernier", "le 1er", "le 31", "le 0", "29 février", "le jeudi 3 mai 2024",
			"on 4 July", "24/12", "le 3/1", "5/13", "01/02/99", "1/1/1969", "31/12/2101", "la semaine dernière", "vendredi saint", "dimanche passé"},
		{"par Zoé", "payé par jean-paul", "Alice a payé", "paid by Bob", "Jean paid", "réglée par d’arc (élo)", "par la poste", "a payé"},
		{"pour Zoé", "avec Jean, Alice & moi", "pour tout le monde", "with everyone", "avec bob", "for me", "pour Jean Martin", "sans Zoé", "avec Jean-Paul.", "pour le chat", "avec D'Arc (Elo) à Lyon"},
		{"courses", "de la boulangerie", "Resto l’Été", "l'œuf d'or", "😀", "Straße", "J’ai acheté du pain", "ПИВО", "n° 4", "a", "-", "ÉCOLE\tprimaire", "e\u0301te", "(cadeau)"},
	}
	r := rand.New(rand.NewSource(7))
	for range 900 {
		var words []string
		for _, i := range r.Perm(len(parts)) {
			if r.Intn(3) > 0 {
				words = append(words, parts[i][r.Intn(len(parts[i]))])
			}
		}
		if r.Intn(5) == 0 {
			words = append(words, parts[0][r.Intn(len(parts[0]))])
		}
		add(strings.Join(words, []string{" ", " ", " ", ", ", "  "}[r.Intn(5)]), start.AddDate(0, 0, -r.Intn(1200)), int64(r.Intn(3)))
	}
	var want bytes.Buffer
	e := json.NewEncoder(&want)
	e.SetEscapeHTML(false)
	if err := e.Encode(f); err != nil {
		t.Fatal(err)
	}
	out := bytes.ReplaceAll(want.Bytes(), []byte(`{"in"`), []byte("\n"+`{"in"`)) // une phrase par ligne : le diff se lit
	if *writeAccord {
		if err := os.WriteFile(file, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, out) {
		t.Errorf("%s n'est plus à jour (%v) : go test -run AccordPhrases -accord, puis Phrase.kt", file, err)
	}
}

func FuzzPhrase(f *testing.F) {
	for _, s := range []string{"32 courses hier", "İ 12 € le 31", "\xff 3 pour Zoé", "le 0", "0/00 €"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		x := newText(s)
		x.date(time.Now())
		x.people([]Member{{ID: 1, Name: "Zoé"}, {ID: 2, Name: ""}, {ID: 3, Name: "a.b("}}, 1)
		x.amount()
		x.label()
	})
}

func TestPhrasePage(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	b := Bill{ProjectID: "maison", What: "Courses", Amount: 5, Timestamp: 100, PayerID: ms[0].ID, CategoryID: 1, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	cats, err := srv.st.Labels("maison", "categories", "")
	if err != nil || len(cats) == 0 {
		t.Fatal("pas de catégorie", err)
	}
	b.CategoryID = cats[0].ID
	if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	wants(t, alice.page("/p/maison/ajouter"), `action="/p/maison/phrase"`, `required aria-describedby="amount-hint" autofocus`)
	rec := alice.do("POST", "/p/maison/phrase", url.Values{"phrase": {"32 courses pour " + ms[1].Name}})
	page := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	wants(t, page, `name="amount" inputmode="decimal" autocomplete="off" value="32"`, `value="Courses"`, "Formulaire rempli", "dernière fois : "+*cats[0].Name,
		`<option value="`+itoa(cats[0].ID)+`" selected>`, `name="for" value="`+itoa(ms[1].ID)+`" checked`, `action="/p/maison/ajouter"`)
	if strings.Contains(page, `name="for" value="`+itoa(ms[0].ID)+`" checked`) || strings.Count(page, " autofocus") != 1 || !strings.Contains(page, `id="phrase-hint" tabindex="-1" autofocus`) {
		t.Error("seule la personne nommée est cochée, et aucun champ ne prend le clavier")
	}
	if bills, _ := srv.st.Bills("maison", BillFilter{}); len(bills) != 1 {
		t.Errorf("la phrase a enregistré une dépense : %d", len(bills))
	}
	page = alice.do("POST", "/p/maison/phrase", url.Values{"phrase": {`"><script>x`}}).Body.String()
	wants(t, page, "Montant pas trouvé", `aria-describedby="amount-hint" autofocus`)
	if strings.Contains(page, "<script>x") {
		t.Error("phrase non échappée")
	}
}

// L'appli reçoit la même lecture que le site ; ce qui n'est pas dit n'est pas dans la réponse.
func TestPhraseAPI(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	h := srv.routes()
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(phrase string) map[string]any {
		t.Helper()
		code, out, raw := apiDo(t, h, pw, "POST", "/projects/maison/phrase", `{"phrase":"`+phrase+`"}`)
		if code != 200 {
			t.Fatalf("%q : %d %s", phrase, code, raw)
		}
		return out
	}
	out := ask("18,50 resto hier pour " + ms[1].Name)
	want := time.Unix(srv.now(), 0).AddDate(0, 0, -1).Format("2006-01-02")
	if out["amount"] != 18.5 || out["what"] != "Resto" || out["date"] != want || fmt.Sprint(out["ower_ids"]) != fmt.Sprint([]any{float64(ms[1].ID)}) {
		t.Errorf("lu : %v", out)
	}
	if _, said := out["payer_id"]; said {
		t.Errorf("payeur inventé : %v", out)
	}
	if out = ask("2 pizzas 18"); len(out) != 1 {
		t.Errorf("deux nombres : seul le libellé est rendu, %v", out)
	}
	if bills, _ := srv.st.Bills("maison", BillFilter{}); len(bills) != 0 {
		t.Errorf("la phrase a enregistré une dépense : %d", len(bills))
	}
	for _, body := range []string{`{}`, `{"phrase":"  "}`, `{"phrase":"` + strings.Repeat("a", 301) + `"}`} {
		if code, _, _ := apiDo(t, h, pw, "POST", "/projects/maison/phrase", body); code != 422 {
			t.Errorf("%.20s : %d", body, code)
		}
	}
	if code, _, _ := apiDo(t, h, pw, "POST", "/projects/inconnu/phrase", `{"phrase":"5 pain"}`); code != 404 {
		t.Errorf("projet d'un autre : %d", code)
	}
}
