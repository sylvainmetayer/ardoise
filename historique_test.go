package main

import (
	"net/url"
	"strings"
	"testing"
)

// La page d'une dépense garde son historique : web, API Cospend, restauration, et ce qui précède la colonne du journal.
func TestBillHistory(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	both := []string{itoa(ms[0].ID), itoa(ms[1].ID)}
	alice.post("/p/maison/ajouter", url.Values{"amount": {"12"}, "what": {"Pain"}, "payer": {both[0]}, "for": both, "date": {"2026-12-10"}})
	b := allBills(t, srv, "maison")[0]
	path := "/p/maison/d/" + itoa(b.ID)
	alice.post(path, url.Values{"amount": {"15"}, "what": {"Pain bis"}, "payer": {both[0]}, "for": both, "date": {"2026-12-10"}})
	srv.recordAPI(pctx{uid: "bob", pid: "maison"}, "edit", b) // API compatible Cospend
	alice.post(path+"/supprimer", nil)
	alice.post("/p/maison/corbeille/"+itoa(b.ID)+"/restaurer", nil)

	body := alice.page(path)
	wants(t, body, "Historique", "a ajouté", "a modifié", "a mis à la corbeille", "a restauré", "<strong>bob</strong>", "Pain bis, 15,00")
	if strings.Contains(body, "date d’avant l’historique") || strings.Contains(body, "ne commence pas à la création") {
		t.Error("avertissement à tort pour une dépense créée après la colonne")
	}
	if i, j := strings.Index(body, "a ajouté"), strings.Index(body, "a restauré"); i < 0 || i > j {
		t.Error("l'historique n'est pas du plus ancien au plus récent")
	}

	// Une dépense d'avant la colonne : rien, ou une suite sans la création.
	old := Bill{ProjectID: "maison", What: "Ancien", Amount: 1, Timestamp: b.Timestamp, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: 1}
	srv.st.SaveBill(&old, []int64{ms[0].ID})
	wants(t, alice.page("/p/maison/d/"+itoa(old.ID)), "Rien n’est noté pour cette dépense : elle date d’avant l’historique.")
	srv.st.AddJournal("maison", 1, "alice", "edit", "Ancien, 1,00 €", old.ID)
	wants(t, alice.page("/p/maison/d/"+itoa(old.ID)), "a modifié", "ne commence pas à la création")

	// Les droits sont ceux de la page Journal : un lien en lecture la lit, un autre projet n'y voit rien.
	srv.st.NewLink("maison", "", levelViewer, nil)
	links, _ := srv.st.Links("maison")
	wants(t, browser{t, srv.routes(), ""}.page("/i/"+links[0].Token+"/d/"+itoa(b.ID)), "Historique", "a ajouté")
	if rows, _, _ := srv.billHistory(wctx{page: page{P: &Project{ID: "autre"}}}, b.ID); len(rows) != 0 {
		t.Error("l'historique passe d'un projet à l'autre")
	}
}
