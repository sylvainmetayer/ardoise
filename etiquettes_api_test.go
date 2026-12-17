package main

import (
	"net/http"
	"testing"
)

// Les catégories et les moyens de paiement par l'API : ajouter, changer, retirer, et les droits.
func TestAPILabels(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	h := srv.routes()
	pw, _ := srv.st.NewAppPassword("alice", "appli", 1)
	const base = "/projects/maison"
	for seg, table := range map[string]string{"categories": "categories", "payment-modes": "payment_modes"} {
		code, l, _ := apiDo(t, h, pw, "POST", base+"/"+seg, `{"name":" Jardin ","icon":"J"}`)
		if code != http.StatusCreated || l["name"] != "Jardin" || l["icon"] != "J" {
			t.Fatalf("%s, ajout : %d %v", seg, code, l)
		}
		id := int64(l["id"].(float64))
		path := base + "/" + seg + "/" + itoa(id)
		if code, l, _ = apiDo(t, h, pw, "PATCH", path, `{"name":"Potager"}`); code != 200 || l["name"] != "Potager" || l["icon"] != "J" {
			t.Errorf("%s, l'icône reste quand seul le nom change : %d %v", seg, code, l)
		}
		apiDo(t, h, pw, "POST", base+"/"+seg, `{"name":"Jardin"}`)
		for _, c := range []struct {
			method, path, body string
			want               int
		}{
			{"POST", base + "/" + seg, `{"name":"Jardin"}`, http.StatusConflict},
			{"PATCH", path, `{"name":"Jardin"}`, http.StatusConflict},
			{"POST", base + "/" + seg, `{}`, http.StatusUnprocessableEntity},
			{"PATCH", path, `{"name":" "}`, http.StatusUnprocessableEntity},
			{"PATCH", base + "/" + seg + "/999999", `{"name":"x"}`, http.StatusNotFound},
		} {
			if code, _, _ := apiDo(t, h, pw, c.method, c.path, c.body); code != c.want {
				t.Errorf("%s %s %s : %d, attendu %d", c.method, c.path, c.body, code, c.want)
			}
		}

		// Retirée : sa dépense reste, sans elle, et le plafond part avec.
		b := Bill{ProjectID: "maison", What: "Terreau", Amount: 12, Timestamp: 1, PayerID: ms[0].ID, OwerIDs: []int64{ms[0].ID}, Repeat: "n"}
		if table == "categories" {
			b.CategoryID = id
			if err := srv.st.SetBudgets("maison", []int64{id}, map[int64]float64{id: 50}); err != nil {
				t.Fatal(err)
			}
		} else {
			b.PaymentModeID = id
		}
		if err := srv.st.SaveBill(&b, b.OwerIDs); err != nil {
			t.Fatal(err)
		}
		// Un lien d'invité, même en écriture, n'y touche pas.
		if err := srv.st.NewLink("maison", "invité", levelParticipant, &ms[0].ID); err != nil {
			t.Fatal(err)
		}
		links, _ := srv.st.Links("maison")
		guest := links[len(links)-1].Token
		for _, m := range []string{"PATCH", "DELETE"} {
			if code, _, _ := apiDo(t, h, guest, m, path, `{"name":"x"}`); code != http.StatusForbidden {
				t.Errorf("invité, %s : %d", m, code)
			}
		}
		if code, _, _ := apiDo(t, h, pw, "DELETE", path, nil); code != http.StatusNoContent {
			t.Errorf("%s, retrait : %d", seg, code)
		}
		got, err := srv.st.Bill("maison", b.ID)
		if err != nil || got.CategoryID != 0 || got.PaymentModeID != 0 {
			t.Errorf("%s, la dépense après le retrait : %+v %v", seg, got, err)
		}
		if caps, _ := srv.st.Budgets("maison"); caps[id] != 0 {
			t.Errorf("plafond d'une catégorie retirée : %v", caps)
		}
	}
}
