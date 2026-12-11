package main

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// La modification en masse : confirmation avant d'écrire, remboursements laissés de côté, une seule notification.
func TestBulkEdit(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	base := "/p/maison"
	name := "Courses"
	if err := srv.st.AddLabel("maison", "categories", Label{Name: &name}); err != nil {
		t.Fatal(err)
	}
	cats, _ := srv.st.Labels("maison", "categories", "a")
	cat := int64(0)
	for _, l := range cats {
		if l.Name != nil && *l.Name == name {
			cat = l.ID
		}
	}
	for _, what := range []string{"Pain", "Lait", "Train"} {
		alice.post(base+"/ajouter", url.Values{"amount": {"10"}, "what": {what}, "payer": {a}, "for": {a, z}, "date": {"2026-12-01"}})
	}
	alice.post(base+"/rembourser", url.Values{"from": {z}, "to": {a}, "amount": {"5"}})
	zero := int64(0)
	bills, _ := srv.st.Bills("maison", BillFilter{Deleted: &zero})
	if len(bills) != 4 {
		t.Fatalf("%d dépenses", len(bills))
	}
	var ids []string
	for _, b := range bills {
		ids = append(ids, itoa(b.ID))
	}
	got := remindBox(t, srv)
	srv.st.SetProjectNtfy("maison", true)
	wants(t, alice.page(base+"?sel=1"), `name="id" value="`+ids[0]+`"`, `action="/p/maison/lot"`, "Toutes les dépenses de la liste (4)")
	if strings.Contains(alice.page(base), `name="id"`) {
		t.Error("cases affichées hors du mode sélection")
	}

	// Refus : rien de coché, aucun changement choisi, catégorie d'un autre projet.
	for _, form := range []url.Values{
		{"to-cat": {itoa(cat)}},
		{"id": ids},
		{"id": ids, "to-cat": {"99999"}},
		{"id": ids, "to-payer": {"99999"}},
	} {
		if rec := alice.do("POST", base+"/lot", form); rec.Code != 422 {
			t.Errorf("POST %v : code %d", form, rec.Code)
		}
	}

	// Premier envoi : la page de confirmation, rien n'est écrit.
	form := url.Values{"id": ids, "to-cat": {itoa(cat)}, "to-payer": {z}}
	rec := alice.do("POST", base+"/lot", form)
	if rec.Code != 200 {
		t.Fatalf("confirmation : code %d", rec.Code)
	}
	wants(t, rec.Body.String(), "3 dépenses seront modifiées.", "Catégorie : Courses", "Payé par : "+ms[1].Name, "1 remboursement garde sa catégorie et son payeur.", `name="confirm" value="1"`)
	if b, _ := srv.st.Bill("maison", bills[0].ID); b.CategoryID != bills[0].CategoryID {
		t.Fatal("écrit avant la confirmation")
	}

	// Confirmation avec un nombre qui n'est plus le bon : la page est redemandée, rien n'est écrit.
	form.Set("confirm", "1")
	form.Set("count", "2")
	if rec := alice.do("POST", base+"/lot", form); rec.Code != 200 {
		t.Fatalf("nombre changé : code %d", rec.Code)
	}
	// Second envoi : tout est écrit, le remboursement ne bouge pas.
	form.Set("count", "3")
	if loc := alice.post(base+"/lot", form); loc != base+"?ok=bulk" {
		t.Fatalf("arrivée : %q", loc)
	}
	after, _ := srv.st.Bills("maison", BillFilter{Deleted: &zero})
	for _, b := range after {
		if b.CategoryID == categoryReimburse {
			if b.PayerID != ms[1].ID {
				t.Error("le payeur du remboursement a changé")
			}
			continue
		}
		if b.CategoryID != cat || b.PayerID != ms[1].ID || len(b.OwerIDs) != 2 {
			t.Errorf("%s : catégorie %d, payeur %d, %d personnes", b.What, b.CategoryID, b.PayerID, len(b.OwerIDs))
		}
	}
	select {
	case msg := <-got:
		if !strings.HasPrefix(msg, "alice a modifié 3 dépenses dans ") {
			t.Errorf("notification : %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Error("pas de notification")
	}
	select {
	case msg := <-got:
		t.Errorf("deuxième notification : %q", msg)
	case <-time.After(200 * time.Millisecond):
	}
	if j, _ := srv.st.Journal("maison", 50); len(j) < 3 {
		t.Errorf("journal : %d lignes", len(j))
	}

	// Toute la liste filtrée : seule la dépense trouvée par la recherche change.
	all := url.Values{"all": {"1"}, "q": {"Pain"}, "to-cat": {"0"}, "confirm": {"1"}, "count": {"1"}}
	alice.post(base+"/lot", all)
	after, _ = srv.st.Bills("maison", BillFilter{Deleted: &zero})
	for _, b := range after {
		if want := b.What != "Pain" && b.CategoryID != categoryReimburse; (b.CategoryID == cat) != want {
			t.Errorf("%s : catégorie %d", b.What, b.CategoryID)
		}
	}
	// Déjà à cette valeur : rien à modifier.
	if rec := alice.do("POST", base+"/lot", all); rec.Code != 422 {
		t.Errorf("rien à modifier : code %d", rec.Code)
	}
}

// L'appli envoie une modification en masse dépense par dépense : une seule notification par minute.
func TestQuietEdit(t *testing.T) {
	srv, _ := setup(t)
	now := int64(1000)
	srv.now = func() int64 { return now }
	if srv.quietEdit("p", "alice") {
		t.Error("première modification muette")
	}
	now += 59
	if !srv.quietEdit("p", "alice") || srv.quietEdit("p", "zoe") || srv.quietEdit("q", "alice") {
		t.Error("la minute de silence ne vaut que pour cette personne et ce projet")
	}
	now += 2
	if srv.quietEdit("p", "alice") {
		t.Error("encore muette après une minute")
	}
}
