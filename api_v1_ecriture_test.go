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
		"payeur inconnu":       `{"what":"x","amount":1,"timestamp":1,"payer_id":999,"ower_ids":[` + a + `]}`,
		"sans bénéficiaire":    `{"what":"x","amount":1,"timestamp":1,"payer_id":` + a + `,"ower_ids":[]}`,
		"montant nul":          `{"what":"x","amount":0,"timestamp":1,"payer_id":` + a + `,"ower_ids":[` + a + `]}`,
		"sans libellé":         `{"what":" ","amount":1,"timestamp":1,"payer_id":` + a + `,"ower_ids":[` + a + `]}`,
		"catégorie d'ailleurs": `{"what":"x","amount":1,"timestamp":1,"payer_id":` + a + `,"ower_ids":[` + a + `],"category_id":9999}`,
		"moyen d'ailleurs":     `{"what":"x","amount":1,"timestamp":1,"payer_id":` + a + `,"ower_ids":[` + a + `],"payment_mode_id":9999}`,
		"répétition inconnue":  `{"what":"x","amount":1,"timestamp":1,"payer_id":` + a + `,"ower_ids":[` + a + `],"repeat":"z"}`,
	} {
		if code, obj, _ := apiDo(t, h, pw, "POST", base, bad); code != http.StatusUnprocessableEntity || obj["error"] == nil {
			t.Errorf("%s : %d %v", name, code, obj)
		}
	}
	for name, bad := range map[string]string{"champ inconnu": `{"what":"x","prix":1}`, "pas du JSON": `what=x`, "trop gros": `{"what":"` + strings.Repeat("x", apiBodyMax) + `"}`} {
		if code, _, _ := apiDo(t, h, pw, "POST", base, bad); code != http.StatusBadRequest {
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

	// Pièce jointe : envoyée, vue dans la synchro, relue, refusée si ce n'est pas une image, retirée.
	before, _ := srv.st.Bill("maison", int64(bill["id"].(float64)))
	if code, _, raw := apiDo(t, h, pw, "PUT", base+"/"+id+"/attachment?name=ticket.jpg", jpegData); code != http.StatusNoContent {
		t.Fatalf("envoi de pièce : %d %s", code, raw)
	}
	after, _ := srv.st.Bill("maison", int64(bill["id"].(float64)))
	if after.LastChanged <= before.LastChanged {
		t.Error("la pièce jointe ne marque pas la dépense modifiée")
	}
	if _, sync, _ := apiDo(t, h, pw, "GET", "/projects/maison/sync", nil); sync["bills"].([]any)[0].(map[string]any)["has_attachment"] != true {
		t.Errorf("synchro sans has_attachment : %v", sync["bills"])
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
