package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestPersonFilter(t *testing.T) {
	_, alice, ms := petiteSetup(t)
	a, z, y := itoa(ms[0].ID), itoa(ms[1].ID), itoa(ms[2].ID)
	add := func(what, payer string, owers ...string) {
		alice.post("/p/maison/ajouter", url.Values{"amount": {"10"}, "what": {what}, "payer": {payer}, "for": owers, "date": {"2026-12-10"}})
	}
	add("Payée", z, a)
	add("Profitée", a, a, z)
	add("Ailleurs", y, a, y)
	body := alice.page("/p/maison?who=" + z)
	wants(t, body, "Payée", "Profitée", "2 dépenses trouvées", "20,00", `value="`+z+`" selected`)
	if strings.Contains(body, "Ailleurs") {
		t.Error("une dépense sans Zoé est listée")
	}
	wants(t, alice.page("/p/maison?who="+z+"&payer="+z), "1 dépense trouvée")
	wants(t, alice.page("/p/maison?who="+z+"&sel=1"), `name="who" value="`+z+`"`) // la modification en masse garde le filtre
}
