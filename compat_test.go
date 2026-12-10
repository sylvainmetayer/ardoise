package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type client struct {
	t        *testing.T
	h        http.Handler
	user, pw string
}

// call envoie un formulaire comme MoneyBuster et rend le code HTTP et le champ ocs.data.
func (c client) call(method, path string, form url.Values) (int, any) {
	c.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pw)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var env struct {
		OCS struct{ Data any } `json:"ocs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		c.t.Fatalf("%s %s : réponse illisible (%d) : %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Code, env.OCS.Data
}

func (c client) ok(method, path string, form url.Values) any {
	c.t.Helper()
	code, data := c.call(method, path, form)
	if code != 200 {
		c.t.Fatalf("%s %s : code %d, données %v", method, path, code, data)
	}
	return data
}

func setup(t *testing.T) (*server, client) {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(st)
	clock := int64(1000)
	srv.now = func() int64 { clock++; return clock }
	pw, err := st.NewAppPassword("alice", "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	return srv, client{t: t, h: srv.routes(), user: "alice", pw: pw}
}

func TestLoginAndDiscovery(t *testing.T) {
	_, c := setup(t)
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, httptest.NewRequest("GET", "/status.php", nil))
	if !strings.Contains(rec.Body.String(), `"installed":true`) {
		t.Errorf("status.php : %s", rec.Body)
	}
	_, caps := client{t: t, h: c.h}.call("GET", "/ocs/v2.php/cloud/capabilities", nil)
	version := caps.(map[string]any)["capabilities"].(map[string]any)["cospend"].(map[string]any)["version"]
	if version != cospendVersion {
		t.Errorf("version annoncée %v", version)
	}
	ping := func(user, pw string) (int, string) {
		req := httptest.NewRequest("GET", "/index.php/apps/cospend/api/ping", nil)
		req.SetBasicAuth(user, pw)
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	if code, body := ping(c.user, c.pw); code != 200 || body != `["alice"]` {
		t.Errorf("ping : %d %s", code, body)
	}
	for i := 0; i < maxFails; i++ {
		if code, _ := ping("alice", "faux"); code != 401 {
			t.Fatalf("mauvais mot de passe, essai %d : code %d", i, code)
		}
	}
	if code, _ := ping(c.user, c.pw); code != 429 {
		t.Errorf("après %d échecs, code %d au lieu de 429", maxFails, code)
	}
}

func TestProjectLifecycle(t *testing.T) {
	srv, c := setup(t)
	info := c.ok("POST", ocsBase+"/projects", url.Values{"id": {"vacances"}, "name": {"Vacances"}}).(map[string]any)
	if info["id"] != "vacances" || info["myaccesslevel"] != 4.0 || info["userid"] != "alice" {
		t.Fatalf("projet créé : %v", info)
	}
	// PHP rend [] pour une table vide : les clients de Cospend s'y attendent.
	if b, ok := info["balance"].([]any); !ok || len(b) != 0 {
		t.Errorf("solde d'un projet vide : %v", info["balance"])
	}
	if len(info["categories"].(map[string]any)) != len(defaultCategories) {
		t.Errorf("catégories par défaut : %v", info["categories"])
	}
	again := c.ok("POST", ocsBase+"/projects", url.Values{"id": {"vacances"}, "name": {"Bis"}}).(map[string]any)
	if again["id"] != "vacances-1" {
		t.Errorf("identifiant déjà pris : %v", again["id"])
	}

	base := ocsBase + "/projects/vacances"
	ids := map[string]string{}
	for name, weight := range map[string]string{"Ana": "1", "Bob": "2"} {
		m := c.ok("POST", base+"/members", url.Values{"name": {name}, "weight": {weight}}).(map[string]any)
		ids[name] = fmt.Sprint(m["id"])
		if _, ok := m["color"].(map[string]any)["r"]; !ok {
			t.Errorf("couleur du membre : %v", m["color"])
		}
	}
	if code, _ := c.call("POST", base+"/members", url.Values{"name": {"Ana"}}); code != 400 {
		t.Errorf("nom en double : code %d", code)
	}

	// MoneyBuster envoie payedFor et les identifiants en clés OCS ; le moyen de paiement « c » est l'ancienne lettre.
	billID := c.ok("POST", base+"/bills", url.Values{
		"date": {"2026-12-10"}, "what": {"Courses"}, "payer": {ids["Ana"]}, "payedFor": {ids["Ana"] + "," + ids["Bob"]},
		"amount": {"30"}, "repeat": {"n"}, "paymentMode": {"c"}, "categoryId": {"1"}, "comment": {"marché"},
	})
	bills := c.ok("GET", base+"/bills?lastChanged=0", nil).(map[string]any)
	list := bills["bills"].([]any)
	if len(list) != 1 || bills["nb_bills"] != 1.0 || len(bills["allBillIds"].([]any)) != 1 {
		t.Fatalf("liste des dépenses : %v", bills)
	}
	bill := list[0].(map[string]any)
	if bill["id"] != billID || bill["date"] != "2026-12-10" || bill["paymentmode"] != "c" || bill["paymentmodeid"] != 1.0 ||
		len(bill["owers"].([]any)) != 2 || bill["comment"] != "marché" || bill["repeat"] != "n" {
		t.Errorf("dépense rendue : %v", bill)
	}

	// Ana paie 30, répartis 10 (poids 1) et 20 (poids 2).
	info = c.ok("GET", base, nil).(map[string]any)
	bal := info["balance"].(map[string]any)
	if bal[ids["Ana"]] != 20.0 || bal[ids["Bob"]] != -20.0 || info["total_spent"] != 30.0 || info["nb_bills"] != 1.0 {
		t.Errorf("soldes : %v, total %v", bal, info["total_spent"])
	}
	settle := c.ok("GET", base+"/settlement", nil).(map[string]any)
	tx := settle["transactions"].([]any)[0].(map[string]any)
	if fmt.Sprint(tx["from"]) != ids["Bob"] || fmt.Sprint(tx["to"]) != ids["Ana"] || tx["amount"] != 20.0 {
		t.Errorf("plan de remboursement : %v", settle)
	}

	// Synchronisation : rien n'a changé depuis l'horodatage rendu, puis une modification réapparaît.
	since := fmt.Sprint(int64(bills["timestamp"].(float64)))
	if n := len(c.ok("GET", base+"/bills?lastChanged="+since, nil).(map[string]any)["bills"].([]any)); n != 0 {
		t.Errorf("%d dépense(s) rendue(s) sans modification", n)
	}
	c.ok("PUT", fmt.Sprintf("%s/bills/%v", base, billID), url.Values{"amount": {"60"}, "payedFor": {ids["Bob"]}})
	changed := c.ok("GET", base+"/bills?lastChanged="+since, nil).(map[string]any)["bills"].([]any)
	if len(changed) != 1 || changed[0].(map[string]any)["amount"] != 60.0 || len(changed[0].(map[string]any)["owerIds"].([]any)) != 1 {
		t.Errorf("dépense modifiée : %v", changed)
	}

	// Suppression : corbeille d'abord, la dépense sort de allBillIds et des soldes.
	c.ok("DELETE", fmt.Sprintf("%s/bills/%v", base, billID), nil)
	after := c.ok("GET", base+"/bills", nil).(map[string]any)
	if len(after["allBillIds"].([]any)) != 0 {
		t.Errorf("la dépense supprimée reste dans allBillIds : %v", after)
	}
	if n := len(c.ok("GET", base+"/bills?deleted=1", nil).(map[string]any)["bills"].([]any)); n != 1 {
		t.Errorf("corbeille : %d dépense(s)", n)
	}
	info = c.ok("GET", base, nil).(map[string]any)
	if info["nb_trashbin_bills"] != 1.0 || info["balance"].(map[string]any)[ids["Ana"]] != 0.0 {
		t.Errorf("après suppression : %v", info)
	}

	// Un membre lié à une dépense (même en corbeille) est désactivé, pas supprimé.
	c.ok("DELETE", base+"/members/"+ids["Bob"], nil)
	if n := len(c.ok("GET", base+"/members", nil).([]any)); n != 2 {
		t.Errorf("membres après désactivation : %d", n)
	}

	// Lien d'invité en lecture seule, avec mot de passe.
	if _, err := srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level, password) VALUES('vacances','l','jeton-secret',1,'s3')`); err != nil {
		t.Fatal(err)
	}
	guest := client{t: t, h: c.h}
	pub := ocsBase + "/public/projects/jeton-secret/s3"
	if g := guest.ok("GET", pub, nil).(map[string]any); g["myaccesslevel"] != 1.0 || g["name"] != "Vacances" {
		t.Errorf("projet vu par l'invité : %v", g)
	}
	if code, _ := guest.call("GET", ocsBase+"/public/projects/jeton-secret/faux", nil); code != 401 {
		t.Errorf("mauvais mot de passe d'invité : code %d", code)
	}
	if code, _ := guest.call("POST", pub+"/bills", url.Values{"amount": {"1"}}); code != 401 {
		t.Errorf("écriture avec un lien en lecture seule : code %d", code)
	}

	// Un autre compte ne voit rien tant que le projet ne lui est pas partagé.
	pw, _ := srv.st.NewAppPassword("bob", "", 1)
	bob := client{t: t, h: c.h, user: "bob", pw: pw}
	if code, _ := bob.call("GET", base, nil); code != 401 {
		t.Errorf("projet d'un autre : code %d", code)
	}
	if n := len(bob.ok("GET", ocsBase+"/projects", nil).([]any)); n != 0 {
		t.Errorf("bob voit %d projet(s)", n)
	}
	srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('vacances','u','bob',2)`)
	if code, _ := bob.call("PUT", base, url.Values{"name": {"Pris"}}); code != 401 {
		t.Errorf("renommage par un simple participant : code %d", code)
	}
	if n := len(bob.ok("GET", ocsBase+"/projects", nil).([]any)); n != 1 {
		t.Errorf("bob voit %d projet(s) après partage", n)
	}

	c.ok("DELETE", base, nil)
	if code, _ := c.call("GET", base, nil); code != 401 {
		t.Errorf("projet supprimé : code %d", code)
	}
}

func TestBillValidation(t *testing.T) {
	_, c := setup(t)
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"p"}, "name": {"P"}})
	base := ocsBase + "/projects/p"
	m := c.ok("POST", base+"/members", url.Values{"name": {"Ana"}}).(map[string]any)
	id := fmt.Sprint(m["id"])
	valid := url.Values{"date": {"2026-01-01"}, "payer": {id}, "payedFor": {id}, "amount": {"1.005"}, "repeat": {"n"}}
	for field, bad := range map[string]string{"payer": "999", "payedFor": "999", "repeat": "x", "date": "hier", "amount": ""} {
		form := url.Values{}
		for k, v := range valid {
			form[k] = v
		}
		form.Set(field, bad)
		if code, data := c.call("POST", base+"/bills", form); code != 400 {
			t.Errorf("%s=%q accepté : code %d, %v", field, bad, code, data)
		}
	}
	// Un montant à trois décimales est gardé tel quel.
	billID := c.ok("POST", base+"/bills", valid)
	if b := c.ok("GET", fmt.Sprintf("%s/bills/%v", base, billID), nil).(map[string]any); b["amount"] != 1.005 {
		t.Errorf("montant gardé : %v", b["amount"])
	}
}

func TestRejectsNonFiniteAndBadIDs(t *testing.T) {
	_, c := setup(t)
	for _, id := range []string{"a b", "a?b", "a/b", "..", "a%b"} {
		if code, _ := c.call("POST", ocsBase+"/projects", url.Values{"id": {id}, "name": {"X"}}); code != 400 {
			t.Errorf("identifiant %q accepté : code %d", id, code)
		}
	}
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"p"}, "name": {"P"}})
	base := ocsBase + "/projects/p"
	id := fmt.Sprint(c.ok("POST", base+"/members", url.Values{"name": {"Ana"}}).(map[string]any)["id"])
	for _, amount := range []string{"Inf", "-Inf", "NaN"} {
		form := url.Values{"date": {"2026-01-01"}, "payer": {id}, "payedFor": {id}, "amount": {amount}, "repeat": {"n"}}
		if code, _ := c.call("POST", base+"/bills", form); code != 400 {
			t.Errorf("montant %s accepté : code %d", amount, code)
		}
	}
	if code, _ := c.call("POST", base+"/members", url.Values{"name": {"Bob"}, "weight": {"Inf"}}); code != 200 {
		t.Errorf("un poids illisible doit être ignoré (poids 1), code %d", code)
	}
}

func TestClientIPTakesLastForwardedHop(t *testing.T) {
	srv, _ := setup(t)
	srv.ipHeader = "X-Forwarded-For"
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.9")
	if ip := srv.clientIP(req); ip != "203.0.113.9" {
		t.Errorf("adresse retenue : %q", ip)
	}
}
