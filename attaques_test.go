package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// attaques : le projet « p » d'alice, une dépense, et trois liens d'invité (lecture, saisie, saisie).
func attaques(t *testing.T) (srv *server, alice client, tokens []string, member, bill string) {
	srv, alice = setup(t)
	srv.userHeader = "Remote-User"
	srv.now = func() int64 { return midi("2026-12-28") }
	alice.ok("POST", ocsBase+"/projects", url.Values{"id": {"p"}, "name": {"P"}})
	member = itoa(int64(alice.ok("POST", ocsBase+"/projects/p/members", url.Values{"name": {"A"}, "userId": {"alice"}}).(map[string]any)["id"].(float64)))
	for i, l := range []int{levelViewer, levelParticipant, levelParticipant} {
		if err := srv.st.NewLink("p", []string{"Bob", "Carole", "Dan"}[i], l, nil); err != nil {
			t.Fatal(err)
		}
	}
	links, _ := srv.st.Links("p")
	for _, l := range links {
		tokens = append(tokens, l.Token)
	}
	bill = itoa(int64(alice.ok("POST", ocsBase+"/projects/p/bills", depense(member)).(float64)))
	return
}

func depense(member string, more ...string) url.Values {
	v := url.Values{"what": {"x"}, "amount": {"5"}, "timestamp": {itoa(midi("2026-12-01"))}, "payer": {member}, "payed_for": {member}, "repeat": {"n"}}
	for i := 0; i+1 < len(more); i += 2 {
		v.Set(more[i], more[i+1])
	}
	return v
}

func invite(token string) string { return ocsBase + "/public/projects/" + token + "/x" }

// Un invité ne lit ni les liens des autres, qui l'y laisseraient entrer après le retrait du sien, ni les comptes.
func TestGuestSeesNoTokenNorAccount(t *testing.T) {
	srv, alice, tokens, _, _ := attaques(t)
	reader := client{t: t, h: alice.h, user: "lecteur"}
	reader.pw, _ = srv.st.NewAppPassword(reader.user, "", 1)
	if _, err := srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('p','u','lecteur',?)`, levelViewer); err != nil {
		t.Fatal(err)
	}
	raw := func(c client, path string) string {
		_, data := c.call("GET", path, nil)
		b, _ := json.Marshal(data)
		return string(b)
	}
	guest := client{t: t, h: alice.h}
	for i, tok := range tokens {
		for _, path := range []string{"", "/members"} {
			body := raw(guest, invite(tok)+path)
			for _, secret := range append([]string{`"alice"`, `"lecteur"`}, tokens...) {
				if strings.Contains(body, secret) {
					t.Errorf("l'invité %d lit %s dans %q", i, secret, path)
				}
			}
		}
	}
	for _, path := range []string{"/projects", "/projects/p"} {
		body, admin := raw(reader, ocsBase+path), raw(alice, ocsBase+path)
		for _, tok := range tokens {
			if strings.Contains(body, tok) {
				t.Errorf("un compte en lecture lit le jeton d'un lien par %s", path)
			}
			if !strings.Contains(admin, tok) {
				t.Errorf("l'administratrice ne voit plus ses liens par %s", path)
			}
		}
	}
}

// Un pas énorme faisait déborder le calcul de la date : elle n'avançait plus, et le serveur tournait sans fin.
func TestAbsurdRepeatIsRefused(t *testing.T) {
	srv, alice, tokens, m, bill := attaques(t)
	guest := client{t: t, h: alice.h}
	for _, bad := range [][]string{
		{"repeat", "d", "repeatfreq", "144115188075855872"}, {"repeatfreq", "-1"}, {"repeatfreq", "1001"},
		{"repeatuntil", strings.Repeat("9", 100000)}, {"paymentmode", strings.Repeat("c", 9)},
	} {
		if code, _ := guest.call("POST", invite(tokens[1])+"/bills", depense(m, bad...)); code != 400 {
			t.Errorf("création %.60v : %d", bad, code)
		}
		if code, _ := guest.call("PUT", invite(tokens[1])+"/bills/"+bill, depense(m, bad...)); code != 400 {
			t.Errorf("modification %.60v : %d", bad, code)
		}
	}
	// Déjà en base : ni boucle, ni dépenses en série le même jour.
	if _, err := srv.st.db.Exec(`UPDATE bills SET repeat='d', repeat_frequency=144115188075855872, repeat_skip='2100-01-01' WHERE id=?`, bill); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.runRepeats() }()
	select {
	case err := <-done:
		if n := len(allBills(t, srv, "p")); err != nil || n != 1 {
			t.Errorf("%d dépenses, %v", n, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("la répétition tourne sans fin")
	}
}

// Une suppression interdite l'est aussi par la modification, et rien ne cache une dépense de la liste et de la corbeille.
func TestEditCannotHideBill(t *testing.T) {
	srv, alice, tokens, m, bill := attaques(t)
	guest, path := client{t: t, h: alice.h}, invite(tokens[1])+"/bills/"+bill
	guest.ok("PUT", path, depense(m, "deleted", "2"))
	if ids, _ := srv.st.BillIDs("p", new(int64)); len(ids) != 0 {
		t.Error("dépense encore dans la liste")
	}
	one := int64(1)
	if ids, _ := srv.st.BillIDs("p", &one); len(ids) != 1 {
		t.Error("dépense absente de la corbeille")
	}
	guest.ok("PUT", path, depense(m, "deleted", "0"))
	alice.ok("PUT", ocsBase+"/projects/p", url.Values{"deletionDisabled": {"true"}})
	for _, v := range []string{"1", "2", "-1"} {
		guest.call("PUT", path, depense(m, "deleted", v))
		if n := len(allBills(t, srv, "p")); n != 1 {
			t.Fatalf("deleted=%s supprime malgré l'interdiction", v)
		}
	}
}

// Un lien d'invité ne remplit pas la base ; les comptes du projet continuent.
func TestGuestBillsAreBounded(t *testing.T) {
	srv, alice, tokens, m, _ := attaques(t)
	b := itoa(int64(alice.ok("POST", ocsBase+"/projects/p/members", url.Values{"name": {"B"}}).(map[string]any)["id"].(float64)))
	defer func(n int64) { maxGuestBills = n }(maxGuestBills)
	maxGuestBills = 1
	guest := client{t: t, h: alice.h}
	if code, _ := guest.call("POST", invite(tokens[1])+"/bills", depense(m)); code != 403 {
		t.Errorf("API Cospend : %d", code)
	}
	web := browser{t, alice.h, ""}
	if code := web.do("POST", "/i/"+tokens[1]+"/ajouter", url.Values{"amount": {"5"}, "what": {"x"}, "payer": {m}, "for": {m}, "date": {"2026-12-01"}}).Code; code != 403 {
		t.Errorf("site : %d", code)
	}
	if code := web.do("POST", "/i/"+tokens[1]+"/rembourser", url.Values{"from": {m}, "to": {b}, "amount": {"1"}}).Code; code != 403 {
		t.Errorf("remboursement : %d", code)
	}
	bearer := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", apiV1+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[1])
		rec := httptest.NewRecorder()
		alice.h.ServeHTTP(rec, req)
		return rec
	}
	args := `"what":"x","amount":5,"payer_id":` + m + `,"ower_ids":[` + m + `]`
	if rec := bearer("/projects/p/bills", `{"timestamp":`+itoa(midi("2026-12-01"))+`,`+args+`}`); rec.Code != 403 {
		t.Errorf("API v1 : %d", rec.Code)
	}
	if rec := bearer("/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_expense","arguments":{"project_id":"p",`+args+`}}}`); !strings.Contains(rec.Body.String(), "too many expenses") {
		t.Errorf("MCP : %s", rec.Body)
	}
	alice.ok("POST", ocsBase+"/projects/p/bills", depense(m))
	if n := len(allBills(t, srv, "p")); n != 2 {
		t.Errorf("%d dépenses, attendu 2", n)
	}
}

// Beaucoup de séries en retard se rattrapent en plusieurs passages, après la dépense du mois, et jamais sans fin.
func TestRepeatsAreBoundedPerProject(t *testing.T) {
	srv, alice, _, m, _ := attaques(t)
	for range 3 {
		alice.ok("POST", ocsBase+"/projects/p/bills", depense(m, "repeat", "d", "timestamp", "86400"))
	}
	alice.ok("POST", ocsBase+"/projects/p/bills", depense(m, "what", "loyer", "repeat", "m", "timestamp", itoa(midi("2026-11-28"))))
	defer func(n int64) { maxRepeatedBills = n }(maxRepeatedBills)
	maxRepeatedBills = 5 + maxRepeats + 10
	for _, want := range []int{5 + maxRepeats, 5 + maxRepeats + 10, 5 + maxRepeats + 10} {
		if err := srv.runRepeats(); err != nil {
			t.Fatal(err)
		}
		bills, rents := allBills(t, srv, "p"), 0
		for _, b := range bills {
			if b.What == "loyer" {
				rents++
			}
		}
		if len(bills) != want || rents != 2 {
			t.Errorf("%d dépenses dont %d loyers, attendu %d et 2", len(bills), rents, want)
		}
	}
}

// Le saut d'un coup tombe le même jour que l'avance pas à pas.
func TestLongSkipIsTheSameAsSteps(t *testing.T) {
	for _, b := range []Bill{{Repeat: "d", RepeatFreq: 1}, {Repeat: "d", RepeatFreq: 7}, {Repeat: "w", RepeatFreq: 3}, {Repeat: "b"}} {
		b.Timestamp = midi("2020-02-28")
		for _, skip := range []string{"2020-02-28", "2020-02-29", "2020-03-06", "2020-03-20", "2020-03-21", "2031-10-26"} {
			b.RepeatSkip, b.RepeatResume = skip, ""
			want := b
			for next := time.Unix(b.Timestamp, 0); next.Format("2006-01-02") <= skip; want.Timestamp = next.Unix() {
				next, _ = stepRepeat(want)
			}
			if got, ok := nextRepeat(b); !ok || got.Unix() != want.Timestamp && skip != "2020-02-28" {
				t.Errorf("%s/%d sauté jusqu'au %s : %s, attendu %s", b.Repeat, b.RepeatFreq, skip, got, time.Unix(want.Timestamp, 0))
			}
			b.RepeatSkip, b.RepeatResume = "", skip // le jour de reprise, lui, compte
			if got, ok := nextRepeat(b); !ok || got.Format("2006-01-02") < skip || got.AddDate(0, 0, -repeatDays(b)).Format("2006-01-02") >= skip && got.AddDate(0, 0, -repeatDays(b)).Unix() > b.Timestamp {
				t.Errorf("%s/%d repris le %s : %s", b.Repeat, b.RepeatFreq, skip, got)
			}
		}
	}
	old := Bill{Repeat: "d", RepeatFreq: 1, Timestamp: 86400, RepeatSkip: "2100-01-01"}
	start := time.Now()
	for range 1000 {
		nextRepeat(old)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("mille séries absurdes en %s", d)
	}
}

// Toutes les routes d'un projet, lues dans le code : ni un autre compte, ni l'invité d'un autre projet, n'y lit ou n'y change rien.
func TestEveryRouteIsolatesProjects(t *testing.T) {
	srv, alice, _, m, bill := attaques(t)
	secret := "libelle-secret"
	alice.ok("PUT", ocsBase+"/projects/p/bills/"+bill, url.Values{"what": {secret}})
	mallory := client{t: t, h: alice.h, user: "mallory"}
	mallory.pw, _ = srv.st.NewAppPassword(mallory.user, "", 1)
	mallory.ok("POST", ocsBase+"/projects", url.Values{"id": {"q"}, "name": {"Q"}})
	srv.st.NewLink("q", "M", levelParticipant, nil)
	links, _ := srv.st.Links("q")
	guestQ := links[0].Token
	// De quoi remarquer un changement hors des dépenses.
	for _, q := range []string{`INSERT INTO categories(project_id, name) VALUES('p','c')`, `INSERT INTO payment_modes(project_id, name) VALUES('p','m')`} {
		if _, err := srv.st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	src := ""
	for _, f := range []string{"web.go", "api_v1.go", "compat.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src += string(b)
	}
	type route struct{ method, path string }
	var routes []route
	for _, x := range regexp.MustCompile(`both\((get|post), "?([^",]*)"?(\+"[^"]*")?`).FindAllStringSubmatch(src, -1) {
		p := strings.Replace(x[2], "pieceSuffix", pieceSuffix, 1) + strings.Trim(x[3], `+"`)
		routes = append(routes, route{strings.ToUpper(x[1]), "/p/p" + p}, route{strings.ToUpper(x[1]), "/i/" + guestQ + p})
	}
	for _, x := range regexp.MustCompile(`\s(get|post)\("/p/\{pid\}([^"]*)"`).FindAllStringSubmatch(src, -1) {
		routes = append(routes, route{strings.ToUpper(x[1]), "/p/p" + x[2]})
	}
	for _, x := range regexp.MustCompile(`"([A-Z]+) "\+apiV1\+"/projects/\{pid\}([^"]*)"`).FindAllStringSubmatch(src, -1) {
		routes = append(routes, route{x[1], apiV1 + "/projects/p" + x[2]}, route{x[1], apiV1 + "/projects/q" + x[2]})
	}
	for _, x := range regexp.MustCompile(`reg\("([A-Z]+)", "([^"]*)"`).FindAllStringSubmatch(src, -1) {
		routes = append(routes, route{x[1], ocsBase + "/projects/p" + x[2]}, route{x[1], ocsBase + "/projects/q" + x[2]}, route{x[1], invite(guestQ) + x[2]})
	}
	if len(routes) < 120 {
		t.Fatalf("%d routes trouvées : le code a changé de forme, à relire", len(routes))
	}
	// Toutes les tables qui parlent du projet « p » ou de sa dépense.
	var tables []string
	rows, err := srv.st.db.Query(`SELECT m.name || ' WHERE ' || CASE c.name WHEN 'id' THEN 'id=''p''' WHEN 'project_id' THEN 'project_id=''p''' ELSE 'bill_id=` + bill + `' END
		FROM sqlite_master m JOIN pragma_table_info(m.name) c
		WHERE m.type='table' AND (c.name='project_id' OR c.name='bill_id' AND m.name NOT IN (SELECT m2.name FROM sqlite_master m2 JOIN pragma_table_info(m2.name) c2 WHERE c2.name='project_id') OR c.name='id' AND m.name='projects')`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, s)
	}
	if rows.Close(); len(tables) < 9 {
		t.Fatalf("tables trouvées : %v", tables)
	}
	state := func() string {
		var dump strings.Builder
		for _, table := range tables {
			rows, err := srv.st.db.Query("SELECT * FROM " + table + " ORDER BY 1, 2")
			if err != nil {
				t.Fatal(err)
			}
			cols, _ := rows.Columns()
			for rows.Next() {
				vals := make([]any, len(cols))
				for i := range vals {
					vals[i] = new(any)
				}
				if err := rows.Scan(vals...); err != nil {
					t.Fatal(err)
				}
				for i := range vals {
					fmt.Fprint(&dump, *vals[i].(*any), "|")
				}
				dump.WriteString(table + "\n")
			}
			rows.Close()
		}
		return dump.String()
	}
	before := state()
	fill := strings.NewReplacer("{bid}", bill, "{billId}", bill, "{mid}", m, "{memberId}", m, "{lid}", "1", "{sid}", "1")
	form := depense(m, "to", "p", "id", bill, "all", "1", "ok", "1", "deleted", "1", "name", "volé", "uid", "mallory", "level", "4", "act", "arreter").Encode()
	for _, rt := range routes {
		for _, who := range []string{"compte", "jeton du compte", "jeton de l'invité"} {
			body, ct := form, "application/x-www-form-urlencoded"
			if strings.HasPrefix(rt.path, apiV1) {
				body, ct = `{"what":"volé","to":"p"}`, "application/json"
			}
			req := httptest.NewRequest(rt.method, fill.Replace(rt.path), strings.NewReader(body))
			req.Header.Set("Content-Type", ct)
			switch who {
			case "compte":
				req.Header.Set("Remote-User", "mallory")
				req.SetBasicAuth(mallory.user, mallory.pw)
			case "jeton du compte":
				req.Header.Set("Authorization", "Bearer "+mallory.pw)
			default:
				req.Header.Set("Authorization", "Bearer "+guestQ)
			}
			rec := httptest.NewRecorder()
			alice.h.ServeHTTP(rec, req)
			srv.fails.hits = map[string][]int64{}
			if strings.Contains(rec.Body.String(), secret) || rec.Code >= http.StatusInternalServerError {
				t.Errorf("%s %s (%s) : %d %.200s", rt.method, rt.path, who, rec.Code, rec.Body)
			}
			if now := state(); now != before {
				t.Fatalf("%s %s (%s) a changé le projet d'une autre :\n%s\n%s", rt.method, rt.path, who, before, now)
			}
			// mallory a pu supprimer son propre projet : il lui est rendu.
			if _, err := srv.st.Project("q"); err != nil {
				mallory.ok("POST", ocsBase+"/projects", url.Values{"id": {"q"}, "name": {"Q"}})
				srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('q','l',?,2)`, guestQ)
			}
		}
	}
	t.Logf("%d routes essayées", len(routes))
}

// Un invité met à la corbeille et restaure ; seuls les comptes suppriment pour de bon, par aucun des trois chemins.
func TestGuestNeverDeletesForGood(t *testing.T) {
	srv, alice, tokens, _, _ := attaques(t)
	id := itoa(allBills(t, srv, "p")[0].ID)
	guest, web := client{t: t, h: alice.h}, browser{t, alice.h, ""}
	for level, tok := range tokens {
		if level == 0 {
			continue // lecture seule
		}
		guest.ok("DELETE", invite(tok)+"/bills/"+id, nil)
		if code, _ := guest.call("DELETE", invite(tok)+"/bills/"+id+"?moveToTrash=false", nil); code != 403 {
			t.Errorf("API Cospend, lien %d : %d", level, code)
		}
		if strings.Contains(web.page("/i/"+tok+"/corbeille"), "/supprimer") {
			t.Errorf("lien %d : la corbeille propose de supprimer pour de bon", level)
		}
		if code := web.do("POST", "/i/"+tok+"/corbeille/"+id+"/supprimer", nil).Code; code != 403 {
			t.Errorf("site, lien %d : %d", level, code)
		}
		for _, path := range []string{"/projects/p/trash/" + id, "/projects/p/trash"} {
			req := httptest.NewRequest("DELETE", apiV1+path, nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			rec := httptest.NewRecorder()
			alice.h.ServeHTTP(rec, req)
			if rec.Code != 403 {
				t.Errorf("API, lien %d, %s : %d", level, path, rec.Code)
			}
		}
		if code := web.do("POST", "/i/"+tok+"/corbeille/"+id+"/restaurer", nil).Code; code >= 400 {
			t.Errorf("restaurer, lien %d : %d", level, code)
		}
	}
	if bs := allBills(t, srv, "p"); len(bs) != 1 || bs[0].Deleted != 0 {
		t.Errorf("après les essais : %+v", bs)
	}
}

// Une personne invitée n'apprend rien des catégories et moyens de paiement d'un autre projet en y rattachant sa dépense.
func TestGuestSearchStaysInProject(t *testing.T) {
	srv, alice, tokens, m, bill := attaques(t)
	alice.ok("POST", ocsBase+"/projects", url.Values{"id": {"q"}, "name": {"Q"}})
	for _, table := range []string{"categories", "payment_modes"} {
		if _, err := srv.st.db.Exec(`INSERT INTO ` + table + `(id, project_id, name) VALUES(9001, 'q', 'secretissime')`); err != nil {
			t.Fatal(err)
		}
	}
	client{t: t, h: alice.h}.ok("PUT", invite(tokens[1])+"/bills/"+bill, depense(m, "categoryId", "9001", "paymentModeId", "9001"))
	if bs := allBills(t, srv, "p"); bs[0].CategoryID != 0 || bs[0].PaymentModeID != 0 {
		t.Errorf("catégorie ou moyen d'un autre projet enregistré : %+v", bs[0])
	}
	// Déjà en base, d'avant ce contrôle.
	if _, err := srv.st.db.Exec(`UPDATE bills SET category_id=9001, payment_mode_id=9001`); err != nil {
		t.Fatal(err)
	}
	if bs, err := srv.st.Bills("p", BillFilter{Search: "secretissime"}); err != nil || len(bs) != 0 {
		t.Errorf("la recherche lit le nom d'un autre projet : %d dépenses, %v", len(bs), err)
	}
}

// Un lien d'invité qui modifie en boucle ne remplit pas le disque et ne fait pas sonner les téléphones à chaque fois ;
// un identifiant répété ne compte qu'une fois.
func TestGuestEditsStaySmall(t *testing.T) {
	srv, alice, tokens, m, bill := attaques(t)
	guest := client{t: t, h: alice.h}
	guest.ok("PUT", invite(tokens[1])+"/bills/"+bill, depense(m, "what", strings.Repeat("é", maxBillWhat), "payed_for", strings.TrimSuffix(strings.Repeat(m+",", 1000), ",")))
	if bs := allBills(t, srv, "p"); len(bs[0].OwerIDs) != 1 || len([]rune(bs[0].What)) != maxBillWhat {
		t.Errorf("%d personnes, libellé de %d", len(bs[0].OwerIDs), len([]rune(bs[0].What)))
	}
	if es, _ := srv.st.Journal("p", 1); len([]rune(es[0].What)) != maxJournalWhat+1 {
		t.Errorf("ligne de journal de %d caractères", len([]rune(es[0].What)))
	}
	if !srv.quietEdit("p", "Carole (invité)") {
		t.Error("la modification suivante préviendrait encore")
	}
}
