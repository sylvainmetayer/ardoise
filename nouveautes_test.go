package main

import (
	"net/url"
	"strings"
	"testing"
)

// Les dépenses que d'autres ont ajoutées ou modifiées depuis le passage précédent sont repérées ; sa propre main, non.
func TestNouveautes(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	clock := int64(1_000_000)
	srv.now = func() int64 { return clock }
	alice.post("/projets", url.Values{"name": {"Voisin"}})
	bill := func(pid, what, who string) Bill {
		b := Bill{ProjectID: pid, What: what, Amount: 5, Timestamp: clock, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: clock}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
		srv.st.AddJournal(pid, clock, who, "add", what, b.ID)
		return b
	}
	list := func() string { return alice.page("/p/maison") }

	if body := list(); strings.Contains(body, "Nouvelle") || strings.Contains(body, "depuis ta dernière visite") {
		t.Error("repère à la première visite")
	}
	clock += 60
	bill("maison", "Pain de bob", "bob")
	bill("maison", "Lait d’alice", "alice")
	bill("voisin", "Ailleurs", "bob")
	clock += 60
	body := list()
	wants(t, body, `Pain de bob <span class="row-flag">Nouvelle</span>`, "1 dépense ajoutée ou modifiée depuis ta dernière visite")
	if strings.Contains(body, "Lait d’alice <span") || strings.Contains(body, "Ailleurs") {
		t.Error("ses propres dépenses ou celles d'un autre projet sont repérées")
	}
	// Recharger, revenir d'une dépense, la suite de la liste : moins de 30 minutes, les repères restent.
	clock += 20 * 60
	wants(t, list(), "Nouvelle")
	clock += 25 * 60 // le dernier accès date de moins de 30 minutes, même si le premier est plus ancien
	wants(t, list(), "Nouvelle")

	// Une modification d'un autre, sur une dépense que j'ai créée : « Modifiée ».
	mine := allBills(t, srv, "maison")
	var lait Bill
	for _, b := range mine {
		if b.What == "Lait d’alice" {
			lait = b
		}
	}
	srv.st.AddJournal("maison", clock, "bob", "edit", "Lait", lait.ID)
	wants(t, list(), `Lait d’alice <span class="row-flag">Modifiée</span>`, "2 dépenses ajoutées ou modifiées")

	// Après plus de 30 minutes sans accès, la visite suivante repart de la précédente : tout est vu.
	clock += 31 * 60
	if body := list(); strings.Contains(body, "row-flag") || strings.Contains(body, "depuis ta dernière visite") {
		t.Errorf("repères gardés après la fenêtre : %s", body)
	}
	// Mais ce qui arrive ensuite, et avant la visite suivante, est repéré.
	clock += 10
	srv.st.AddJournal("maison", clock, "Ardoise", "repeat", "Loyer", lait.ID)
	clock += 10
	wants(t, list(), "Nouvelle", "1 dépense ajoutée")

	// Un lien d'invité n'a pas de passage.
	srv.st.NewLink("maison", "", levelViewer, nil)
	links, _ := srv.st.Links("maison")
	if body := (browser{t, srv.routes(), ""}).page("/i/" + links[0].Token); strings.Contains(body, "row-flag") {
		t.Error("repère pour un invité")
	}
}

// La page rechargée par live.js ne compte pas comme une visite : au retour, les repères sont encore là.
func TestNouveautesAutoReload(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	clock := int64(1_000_000)
	srv.now = func() int64 { return clock }
	alice.page("/p/maison")
	add := func(what string) {
		clock += 3600
		b := Bill{ProjectID: "maison", What: what, Amount: 5, Timestamp: clock, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: clock}
		if err := srv.st.SaveBill(&b, []int64{ms[0].ID}); err != nil {
			t.Fatal(err)
		}
		srv.st.AddJournal("maison", clock, "bob", "add", what, b.ID)
		wants(t, alice.do("GET", "/p/maison", nil, "Cookie", "auto=1").Body.String(), what+` <span class="row-flag">Nouvelle</span>`)
	}
	add("Pain")
	add("Lait")
	clock += 3600
	wants(t, alice.page("/p/maison"), `Pain <span class="row-flag">Nouvelle</span>`, `Lait <span class="row-flag">Nouvelle</span>`)
}
