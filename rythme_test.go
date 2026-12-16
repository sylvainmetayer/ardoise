package main

import (
	"net/url"
	"testing"
)

// Le pas d'une dépense répétée se règle sur le site, et une modification qui ne l'envoie pas le garde.
func TestRepeatEvery(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	id := itoa(ms[0].ID)
	form := func(more url.Values) url.Values {
		v := url.Values{"amount": {"90"}, "what": {"Assurance"}, "payer": {id}, "for": {id}, "date": {"2026-12-10"}, "repeat": {"m"}}
		for k, x := range more {
			v[k] = x
		}
		return v
	}
	freq := func() int64 { return allBills(t, srv, "maison")[0].RepeatFreq }
	alice.post("/p/maison/ajouter", form(url.Values{"every": {"3"}}))
	path := "/p/maison/d/" + itoa(allBills(t, srv, "maison")[0].ID)
	for _, c := range []struct {
		send url.Values
		code int
		want int64
	}{
		{nil, 303, 3}, // formulaire sans le champ
		{url.Values{"every": {"0"}}, 422, 3},
		{url.Values{"every": {"1001"}}, 422, 3},
		{url.Values{"every": {"deux"}}, 422, 3},
		{url.Values{"repeat": {"b"}, "every": {"5"}}, 303, 3}, // rythme qui ignore le pas
		{url.Values{"every": {"6"}}, 303, 6},
	} {
		code := alice.do("POST", path, form(c.send)).Code
		if got := freq(); code != c.code || got != c.want {
			t.Errorf("%v : code %d, pas %d, attendu %d et %d", c.send, code, got, c.code, c.want)
		}
	}
	wants(t, alice.page(path), `name="every" type="number" min="1" max="1000" inputmode="numeric" value="6"`)
}
