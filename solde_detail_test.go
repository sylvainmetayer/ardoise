package main

import (
	"html"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// La page d'une personne dans les soldes : ses lignes retombent sur le solde de /soldes, même formule que Balances.
func TestBalanceDetailAddsUp(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	base := "/p/maison"
	a, z, y := itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)
	alice.post(base+"/membres", url.Values{"id": {z}, "name": {"Zoé"}, "weight": {"2"}, "activated": {"1"}}) // le poids d'aujourd'hui compte
	alice.post(base+"/ajouter", url.Values{"amount": {"30"}, "what": {"Courses"}, "payer": {a}, "for": {a, z, y}, "date": {"2026-12-01"}})
	alice.post(base+"/ajouter", url.Values{"amount": {"10"}, "what": {"Pain"}, "payer": {z}, "for": {z, y}, "date": {"2026-12-02"}})
	alice.post(base+"/ajouter", url.Values{"amount": {"7"}, "what": {"Seul"}, "payer": {y}, "for": {y}, "date": {"2026-12-03"}})
	for i := 0; i < 7; i++ { // des tiers qui ne tombent pas juste : les arrondis ligne à ligne s'accumulent
		alice.post(base+"/ajouter", url.Values{"amount": {"10"}, "what": {"Tiers"}, "payer": {a}, "for": {a, z}, "date": {"2026-12-04"}})
	}
	alice.post(base+"/rembourser", url.Values{"from": {y}, "to": {a}, "amount": {"5"}})
	members, _ := srv.st.Members("maison", 0)
	bills := allBills(t, srv, "maison")
	bal := Balances(members, bills)
	soldes := alice.page(base + "/soldes")
	for _, m := range ms {
		wants(t, soldes, `href="`+base+`/soldes/`+itoa(m.ID)+`"`)
		page := alice.page(base + "/soldes/" + itoa(m.ID))
		wants(t, page, signed(bal[m.ID]), "Remboursements donnés", "Les dépenses qui comptent")
		if strings.Contains(page, "data-suite") {
			t.Error("une seule page suffit ici")
		}
		var sum float64
		for _, b := range bills {
			e := Balances(members, []Bill{b})[m.ID]
			sum += e
			if b.PayerID == m.ID || slices.Contains(b.OwerIDs, m.ID) {
				wants(t, page, base+"/d/"+itoa(b.ID), signed(e))
			} else if strings.Contains(page, base+"/d/"+itoa(b.ID)+`"`) {
				t.Errorf("%s : la dépense %s ne le concerne pas", m.Name, b.What)
			}
		}
		if math.Abs(sum-bal[m.ID]) > 1e-9 {
			t.Errorf("%s : lignes %v, solde %v", m.Name, sum, bal[m.ID])
		}
		if cents := shownCents(page); cents != int(math.Round(bal[m.ID]*100)) {
			t.Errorf("%s : les lignes affichées font %d centimes, le solde %v", m.Name, cents, bal[m.ID])
		}
	}
	wants(t, alice.page(base+"/soldes/"+y), "Remboursements donnés", money(5))
	if rec := alice.do("GET", base+"/soldes/99999", nil); rec.Code != 404 {
		t.Errorf("personne inconnue : code %d", rec.Code)
	}
	// Un invité y accède aussi, en lecture.
	alice.post(base+"/liens", url.Values{"member": {a}, "level": {"1"}})
	links, _ := srv.st.Links("maison")
	guest := browser{t, srv.routes(), ""}
	wants(t, guest.page("/i/"+links[0].Token+"/soldes/"+a), "Les dépenses qui comptent")
}

// Un solde qui tombe pile sur un demi-centime : la page des soldes et celle de la personne écrivent le même, et les lignes aussi.
func TestBalanceDetailHalfCent(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	for i := range 25 {
		amount := strconv.FormatFloat(float64(1001+i*346)/100, 'f', 2, 64) // un centime sur deux impair
		alice.post("/p/maison/ajouter", url.Values{"amount": {amount}, "what": {"x"}, "payer": {itoa(ms[i%2].ID)}, "for": {itoa(ms[0].ID), itoa(ms[1].ID)}, "date": {"2026-12-01"}})
		bal, _, _ := srv.balances("maison")
		for _, m := range ms[:2] {
			page := alice.page("/p/maison/soldes/" + itoa(m.ID))
			wants(t, page, `">`+html.EscapeString(signed(bal[m.ID]))+"</span>")
			sign := 1
			if bal[m.ID] < 0 {
				sign = -1
			}
			if want := sign * int(math.Round(math.Abs(bal[m.ID])*100)); shownCents(page) != want {
				t.Errorf("après %d dépenses, %s : lignes %d, solde %d", i+1, m.Name, shownCents(page), want)
			}
		}
	}
}

// shownCents additionne les effets écrits sur la page, ligne à ligne.
func shownCents(page string) int {
	total := 0
	for _, m := range regexp.MustCompile(`row-meta num">([+−])?[\s\x{a0}\x{202f}]*([\d\x{202f}\x{a0}]+),(\d\d)`).FindAllStringSubmatch(html.UnescapeString(page), -1) {
		n, _ := strconv.Atoi(strings.NewReplacer("\u202f", "", "\u00a0", "").Replace(m[2]) + m[3])
		if m[1] == "−" {
			n = -n
		}
		total += n
	}
	return total
}

// Une adresse avec un numéro de page énorme (écrite à la main, ou un vieux favori) doit donner une page vide, pas une erreur.
func TestHugePageNumber(t *testing.T) {
	_, alice, ms := petiteSetup(t)
	base := "/p/maison"
	alice.post(base+"/ajouter", url.Values{"amount": {"10"}, "what": {"Pain"}, "payer": {itoa(ms[0].ID)}, "for": {itoa(ms[0].ID)}, "date": {"2026-12-01"}})
	for _, page := range []string{"9223372036854775807", "184467440737095517", "99999999999999999999", "-5"} {
		for _, path := range []string{base + "/soldes/" + itoa(ms[0].ID), base} {
			if rec := alice.do("GET", path+"?page="+page, nil); rec.Code != 200 {
				t.Errorf("%s?page=%s : %d", path, page, rec.Code)
			}
		}
	}
}
