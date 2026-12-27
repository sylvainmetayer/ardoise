package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// apiDo envoie une demande à l'API v1 ; body : une chaîne JSON, des octets (pièce jointe) ou rien.
func apiDo(t *testing.T, h http.Handler, token, method, path string, body any, headers ...string) (int, map[string]any, []byte) {
	t.Helper()
	var rd *bytes.Reader
	switch v := body.(type) {
	case string:
		rd = bytes.NewReader([]byte(v))
	case []byte:
		rd = bytes.NewReader(v)
	default:
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, apiV1+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var obj map[string]any
	json.Unmarshal(rec.Body.Bytes(), &obj)
	return rec.Code, obj, rec.Body.Bytes()
}

func TestAPIv1Write(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	srv.st.piecesDir = t.TempDir()
	clock := int64(1700000100) // une date d'aujourd'hui : l'API borne les dates des dépenses
	srv.now = func() int64 { clock++; return clock }
	h := srv.routes()
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	a, z := itoa(ms[0].ID), itoa(ms[1].ID)
	base := "/projects/maison/bills"
	body := `{"what":" Pain ","amount":4.204,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `,` + z + `,` + a + `],"category_id":1,"payment_mode_id":1}`
	key := "0123456789abcdef-KEY"

	code, bill, _ := apiDo(t, h, pw, "POST", base, body, "Idempotency-Key", key)
	if code != http.StatusCreated || bill["what"] != "Pain" || bill["amount"] != 4.2 || len(bill["ower_ids"].([]any)) != 2 || bill["has_attachment"] != false {
		t.Fatalf("création : %d %v", code, bill)
	}
	id := itoa(int64(bill["id"].(float64)))
	// Rejouée avec la même clé : la même dépense, pas une deuxième.
	if code, again, _ := apiDo(t, h, pw, "POST", base, body, "Idempotency-Key", key); code != 200 || again["id"] != bill["id"] {
		t.Errorf("rejeu : %d %v", code, again)
	}
	if n := len(allBills(t, srv, "maison")); n != 1 {
		t.Fatalf("%d dépenses après le rejeu", n)
	}
	if stored, _ := srv.st.Bill("maison", int64(bill["id"].(float64))); stored.PaymentMode != "c" {
		t.Errorf("lettre Cospend du moyen de paiement : %q", stored.PaymentMode)
	}
	for name, bad := range map[string]string{
		"payeur inconnu":       `{"what":"x","amount":1,"timestamp":1700000000,"payer_id":999,"ower_ids":[` + a + `]}`,
		"sans bénéficiaire":    `{"what":"x","amount":1,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[]}`,
		"montant nul":          `{"what":"x","amount":0,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `]}`,
		"sans libellé":         `{"what":" ","amount":1,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `]}`,
		"catégorie d'ailleurs": `{"what":"x","amount":1,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `],"category_id":9999}`,
		"moyen d'ailleurs":     `{"what":"x","amount":1,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `],"payment_mode_id":9999}`,
		"répétition inconnue":  `{"what":"x","amount":1,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `],"repeat":"z"}`,
	} {
		if code, obj, _ := apiDo(t, h, pw, "POST", base, bad); code != http.StatusUnprocessableEntity || obj["error"] == nil {
			t.Errorf("%s : %d %v", name, code, obj)
		}
	}
	for name, bad := range map[string]string{"champ inconnu": `{"what":"x","prix":1}`, "pas du JSON": `what=x`} {
		if code, _, _ := apiDo(t, h, pw, "POST", base, bad); code != http.StatusBadRequest {
			t.Errorf("%s : %d", name, code)
		}
	}
	if code, _, _ := apiDo(t, h, pw, "POST", base, `{"what":"`+strings.Repeat("x", apiBodyMax)+`"}`); code != http.StatusRequestEntityTooLarge {
		t.Errorf("corps trop gros : %d", code)
	}
	for name, bad := range map[string]string{
		"date de 1970":   `{"what":"x","amount":1,"timestamp":1,"payer_id":` + a + `,"ower_ids":[` + a + `],"repeat":"d"}`,
		"date lointaine": `{"what":"x","amount":1,"timestamp":99999999999,"payer_id":` + a + `,"ower_ids":[` + a + `]}`,
	} {
		if code, _, _ := apiDo(t, h, pw, "POST", base, bad); code != http.StatusUnprocessableEntity {
			t.Errorf("%s : %d", name, code)
		}
	}
	if code, _, _ := apiDo(t, h, pw, "POST", base, body, "Idempotency-Key", "court"); code != http.StatusBadRequest {
		t.Errorf("clé trop courte : %d", code)
	}

	// Modification : seuls les champs envoyés changent.
	code, edited, _ := apiDo(t, h, pw, "PATCH", base+"/"+id, `{"what":"Baguette","ower_ids":[`+z+`]}`)
	if code != 200 || edited["what"] != "Baguette" || edited["amount"] != 4.2 || len(edited["ower_ids"].([]any)) != 1 || edited["category_id"] != float64(1) {
		t.Fatalf("modification : %d %v", code, edited)
	}
	if code, _, _ := apiDo(t, h, pw, "PATCH", base+"/99999", `{"what":"x"}`); code != http.StatusNotFound {
		t.Errorf("modification d'une dépense absente : %d", code)
	}

	// Une dépense venue d'ailleurs avec des valeurs que l'API refuserait reste modifiable et restaurable ;
	// l'appli peut renvoyer telle quelle une dépense reçue de la synchro.
	odd := Bill{ProjectID: "maison", What: "", Amount: 5, Timestamp: 100, PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 0, Deleted: 1, LastChanged: 1}
	if err := srv.st.SaveBill(&odd, []int64{ms[0].ID}); err != nil {
		t.Fatal(err)
	}
	if code, back, _ := apiDo(t, h, pw, "PATCH", base+"/"+itoa(odd.ID), `{"deleted":false,"id":1,"has_attachment":false,"last_changed":3}`); code != 200 || back["deleted"] != false {
		t.Errorf("restauration d'une dépense importée : %d %v", code, back)
	}
	// Une personne sortie du partage ne reçoit pas de nouvelle dépense, mais garde les siennes modifiables.
	gone := ms[2]
	gone.Activated = false
	if err := srv.st.SaveMember(&gone); err != nil {
		t.Fatal(err)
	}
	g := itoa(gone.ID)
	if code, _, _ := apiDo(t, h, pw, "POST", base, `{"what":"x","amount":1,"timestamp":1700000000,"payer_id":`+g+`,"ower_ids":[`+a+`]}`); code != http.StatusUnprocessableEntity {
		t.Errorf("payeur sorti du partage : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "PATCH", base+"/"+id, `{"ower_ids":[`+g+`]}`); code != http.StatusUnprocessableEntity {
		t.Errorf("bénéficiaire sorti du partage : %d", code)
	}

	// Pièce jointe : envoyée, vue dans la synchro, relue, refusée si ce n'est pas une image, retirée.
	before, _ := srv.st.Bill("maison", int64(bill["id"].(float64)))
	if code, _, raw := apiDo(t, h, pw, "PUT", base+"/"+id+"/attachment?name=ticket.jpg", jpegData); code != http.StatusNoContent {
		t.Fatalf("envoi de pièce : %d %s", code, raw)
	}
	after, _ := srv.st.Bill("maison", int64(bill["id"].(float64)))
	if after.LastChanged <= before.LastChanged {
		t.Error("la pièce jointe ne marque pas la dépense modifiée")
	}
	_, sync, _ := apiDo(t, h, pw, "GET", "/projects/maison/sync", nil)
	for _, row := range sync["bills"].([]any) {
		if r := row.(map[string]any); r["has_attachment"] != (r["id"] == bill["id"]) {
			t.Errorf("synchro, has_attachment de la dépense %v : %v", r["id"], r["has_attachment"])
		}
	}
	if code, _, raw := apiDo(t, h, pw, "GET", base+"/"+id+"/attachment", nil); code != 200 || !bytes.Equal(raw, jpegData) {
		t.Errorf("lecture de pièce : %d, %d octets", code, len(raw))
	}
	if code, _, _ := apiDo(t, h, pw, "PUT", base+"/"+id+"/attachment?name=x.jpg", []byte("<html>pas une image</html>")); code != http.StatusUnsupportedMediaType {
		t.Errorf("pièce qui n'est pas une image : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "PUT", base+"/"+id+"/attachment", bytes.Repeat([]byte{0xff}, pieceMax+1)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("pièce trop grosse : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "DELETE", base+"/"+id+"/attachment", nil); code != http.StatusNoContent {
		t.Errorf("retrait de pièce : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "GET", base+"/"+id+"/attachment", nil); code != http.StatusNotFound {
		t.Errorf("pièce après retrait : %d", code)
	}

	// Corbeille : DELETE y met la dépense (deux fois sans erreur), deleted:false l'en sort.
	for i := 0; i < 2; i++ {
		if code, _, _ := apiDo(t, h, pw, "DELETE", base+"/"+id, nil); code != http.StatusNoContent {
			t.Errorf("corbeille, appel %d : %d", i+1, code)
		}
	}
	if b, _ := srv.st.Bill("maison", int64(bill["id"].(float64))); b.Deleted == 0 {
		t.Error("la dépense n'est pas à la corbeille")
	}
	if code, back, _ := apiDo(t, h, pw, "PATCH", base+"/"+id, `{"deleted":false}`); code != 200 || back["deleted"] != false {
		t.Errorf("sortie de corbeille : %d %v", code, back)
	}
	// Projet qui interdit les suppressions : ni DELETE, ni deleted:true.
	p, _ := srv.st.Project("maison")
	p.DeletionDisabled = true
	srv.st.SaveProject(&p, false)
	if code, _, _ := apiDo(t, h, pw, "DELETE", base+"/"+id, nil); code != http.StatusForbidden {
		t.Errorf("suppression interdite, DELETE : %d", code)
	}
	if code, _, _ := apiDo(t, h, pw, "PATCH", base+"/"+id, `{"deleted":true}`); code != http.StatusForbidden {
		t.Errorf("suppression interdite, deleted:true : %d", code)
	}

	// Un lien en lecture ne peut rien écrire ; un compte sans accès ne voit pas le projet.
	alice.post("/p/maison/liens", url.Values{"member": {z}, "level": {"1"}})
	links, _ := srv.st.Links("maison")
	for _, try := range [][2]string{{"POST", base}, {"PATCH", base + "/" + id}, {"DELETE", base + "/" + id}, {"PUT", base + "/" + id + "/attachment"}, {"DELETE", base + "/" + id + "/attachment"}} {
		if code, _, _ := apiDo(t, h, links[0].Token, try[0], try[1], body); code != http.StatusForbidden {
			t.Errorf("lien en lecture, %s %s : %d", try[0], try[1], code)
		}
	}
	if code, _, _ := apiDo(t, h, links[0].Token, "GET", base+"/"+id+"/attachment", nil); code != http.StatusNotFound {
		t.Errorf("lien en lecture, pièce absente : %d", code)
	}
	bob, _ := srv.st.NewAppPassword("bob", "appli", 1)
	if code, _, _ := apiDo(t, h, bob, "POST", base, body); code != http.StatusNotFound {
		t.Errorf("compte sans accès : %d", code)
	}
}

// Ticket-Total : le total d'une saisie découpée, rendu en ticket_total ; un en-tête invalide est ignoré, jamais un refus.
func TestAPIv1TicketTotal(t *testing.T) {
	srv, _, ms := petiteSetup(t)
	srv.now = func() int64 { return 1700000100 }
	h := srv.routes()
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	a := itoa(ms[0].ID)
	body := `{"what":"Ticket (a)","amount":4,"timestamp":1700000000,"payer_id":` + a + `,"ower_ids":[` + a + `]}`
	code, bill, _ := apiDo(t, h, pw, "POST", "/projects/maison/bills", body, "Ticket-Total", "12.5")
	if code != http.StatusCreated || bill["ticket_total"] != 12.5 {
		t.Fatalf("création : %d %v", code, bill)
	}
	if code, _, raw := apiDo(t, h, pw, "GET", "/projects/maison/sync", nil); code != 200 || !strings.Contains(string(raw), `"ticket_total":12.5`) {
		t.Errorf("synchro : %d %s", code, raw)
	}
	for _, bad := range []string{"3", "abc", "NaN", "1e12"} {
		if code, got, _ := apiDo(t, h, pw, "POST", "/projects/maison/bills", body, "Ticket-Total", bad); code != http.StatusCreated || got["ticket_total"] != nil {
			t.Errorf("Ticket-Total %q : %d %v", bad, code, got)
		}
	}
	// Sans l'en-tête, rien dans la réponse ; la modification renvoyant ticket_total est tolérée et ne le change pas.
	_, plain, _ := apiDo(t, h, pw, "POST", "/projects/maison/bills", body)
	if _, ok := plain["ticket_total"]; ok {
		t.Errorf("dépense seule : %v", plain)
	}
	id := itoa(int64(bill["id"].(float64)))
	if code, got, _ := apiDo(t, h, pw, "PATCH", "/projects/maison/bills/"+id, `{"ticket_total":99,"amount":5}`); code != 200 || got["ticket_total"] != 12.5 {
		t.Errorf("modification : %d %v", code, got)
	}
}

func TestAPIv1Move(t *testing.T) {
	srv, alice, ms := petiteSetup(t)
	h := srv.routes()
	pw, err := srv.st.NewAppPassword("alice", "appli", 1)
	if err != nil {
		t.Fatal(err)
	}
	alice.post("/projets", url.Values{"name": {"Voyage"}})
	b := Bill{ProjectID: "maison", What: "Pain", Amount: 5, Timestamp: srv.now(), PayerID: ms[0].ID, PaymentMode: "n", Repeat: "n", RepeatFreq: 1, LastChanged: srv.now()}
	if err := srv.st.SaveBill(&b, []int64{ms[0].ID, ms[1].ID}); err != nil {
		t.Fatal(err)
	}
	path := "/projects/maison/bills/" + itoa(b.ID) + "/move"

	code, out, _ := apiDo(t, h, pw, "POST", path, `{"to":"voyage"}`)
	if code != http.StatusUnprocessableEntity || len(out["missing"].([]any)) != 1 || out["missing"].([]any)[0] != "Zoé" {
		t.Fatalf("personne absente : %d %v", code, out)
	}
	for _, to := range []string{`{"to":"maison"}`, `{"to":"inconnu"}`, `{}`} {
		if code, _, _ := apiDo(t, h, pw, "POST", path, to); code != http.StatusUnprocessableEntity {
			t.Errorf("destination %s : %d", to, code)
		}
	}
	srv.publicURL = "https://ardoise.example"
	_, l, _ := apiDo(t, h, pw, "POST", "/projects/maison/links", `{"member_id":`+itoa(ms[1].ID)+`,"access_level":2}`)
	guest := strings.TrimPrefix(l["url"].(string), "https://ardoise.example/i/")
	if code, _, _ := apiDo(t, h, guest, "POST", path, `{"to":"voyage"}`); code != http.StatusForbidden {
		t.Errorf("invité : %d", code)
	}

	alice.post("/p/voyage/membres", url.Values{"id": {"0"}, "name": {"Zoé"}, "weight": {"1"}, "activated": {"1"}})
	code, out, _ = apiDo(t, h, pw, "POST", path, `{"to":"voyage"}`)
	if code != 200 || out["project_id"] != "voyage" || out["bill"].(map[string]any)["what"] != "Pain" {
		t.Fatalf("déplacement : %d %v", code, out)
	}
	if len(allBills(t, srv, "maison")) != 0 || len(allBills(t, srv, "voyage")) != 1 {
		t.Error("la dépense n'a pas changé de projet")
	}
	if code, _, _ := apiDo(t, h, pw, "POST", path, `{"to":"voyage"}`); code != http.StatusNotFound {
		t.Errorf("rejeu : %d", code)
	}
}
