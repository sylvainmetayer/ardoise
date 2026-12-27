package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"rsc.io/qr"
)

// raw envoie une requête comme MoneyBuster et rend le code et le corps tel quel.
func raw(h http.Handler, method, target string, form url.Values, user, pw string) (int, string) {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if user != "" {
		req.SetBasicAuth(user, pw)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func jsonOf(t *testing.T, body string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("JSON illisible : %q", body)
	}
	return v
}

func captureLog(t *testing.T) *bytes.Buffer {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })
	return &logs
}

// mbProject prépare un projet « trip » (Ana, Bob) et rend le jeton d'un lien en saisie et d'un lien en lecture.
func mbProject(t *testing.T, srv *server, c client) (edit, view string, ana, bob int64) {
	edit, view, _, ana, bob = mbProjectLevels(t, srv, c)
	return
}

// mbProjectLevels rend en plus le jeton d'un lien qui gère aussi les personnes (niveau 3).
func mbProjectLevels(t *testing.T, srv *server, c client) (edit, view, maint string, ana, bob int64) {
	t.Helper()
	c.ok("POST", ocsBase+"/projects", url.Values{"id": {"trip"}, "name": {"Trip"}})
	ana = int64(c.ok("POST", ocsBase+"/projects/trip/members", url.Values{"name": {"Ana"}}).(map[string]any)["id"].(float64))
	bob = int64(c.ok("POST", ocsBase+"/projects/trip/members", url.Values{"name": {"Bob"}}).(map[string]any)["id"].(float64))
	if err := srv.st.NewLink("trip", "Bob", levelParticipant, &bob); err != nil {
		t.Fatal(err)
	}
	if err := srv.st.NewLink("trip", "Lecture", levelViewer, nil); err != nil {
		t.Fatal(err)
	}
	if err := srv.st.NewLink("trip", "Gestion", levelMaintainer, nil); err != nil {
		t.Fatal(err)
	}
	links, err := srv.st.Links("trip")
	if err != nil || len(links) != 3 {
		t.Fatalf("liens : %v %v", links, err)
	}
	return links[0].Token, links[1].Token, links[2].Token, ana, bob
}

// Les requêtes que MoneyBuster fait hors OCS pour un projet à lien (VersatileProjectSyncClient.java),
// avec le corps qu'il sait lire (ServerResponse.java, MoneyBusterServerSyncHelper.java).
func TestLegacyPublicAPI(t *testing.T) {
	srv, c := setup(t)
	logs := captureLog(t)
	edit, view, maint, ana, bob := mbProjectLevels(t, srv, c)
	h := c.h
	api := func(tok, rest string) string {
		return "/index.php/apps/cospend/api/projects/" + tok + "/no-pass" + rest
	}
	do := func(method, tok, rest string, form url.Values) (int, string) {
		return raw(h, method, api(tok, rest), form, "", "")
	}

	// getProject : l'objet seul, sans enveloppe (ServerResponse.java:67-75).
	code, body := do("GET", edit, "", nil)
	proj, _ := jsonOf(t, body).(map[string]any)
	if code != 200 || proj["name"] != "Trip" || proj["myaccesslevel"] != 2.0 || proj["ocs"] != nil || len(proj["members"].([]any)) != 2 {
		t.Fatalf("projet : %d %s", code, body)
	}
	// getMembers : un tableau nu (ServerResponse.java:78-83).
	if code, body = do("GET", edit, "/members", nil); code != 200 || len(jsonOf(t, body).([]any)) != 2 {
		t.Errorf("membres : %d %s", code, body)
	}
	// Les personnes restent aux comptes : un lien, même de niveau supérieur (importé de Cospend), est ramené à la saisie.
	for _, tok := range []string{edit, maint} {
		if code, _ = do("POST", tok, "/members", url.Values{"name": {"Zoé"}}); code != 401 {
			t.Errorf("membre créé par un lien : %d", code)
		}
	}
	cleo := int64(c.ok("POST", ocsBase+"/projects/trip/members", url.Values{"name": {"Cleo"}}).(map[string]any)["id"].(float64))
	// createRemoteBill avec les clés d'avant Cospend 1.6.1 (VersatileProjectSyncClient.java:660-663) : l'identifiant nu.
	form := url.Values{"date": {"2026-12-10"}, "timestamp": {"1796900000"}, "what": {"Courses"}, "comment": {""}, "repeat": {"n"},
		"payer": {fmt.Sprint(ana)}, "payed_for": {fmt.Sprintf("%d,%d,%d", ana, bob, cleo)}, "amount": {"30"},
		"paymentmode": {"c"}, "categoryid": {"1"}, "paymentmodeid": {"1"}}
	code, body = do("POST", edit, "/bills", form)
	billID, err := strconv.ParseInt(body, 10, 64)
	if code != 200 || err != nil || billID <= 0 {
		t.Fatalf("création de dépense : %d %q", code, body)
	}
	// getBills passe par apiv2 (VersatileProjectSyncClient.java:844) : liste, identifiants et horodatage.
	code, body = raw(h, "GET", "/index.php/apps/cospend/apiv2/projects/"+edit+"/no-pass/bills?lastchanged=0", nil, "", "")
	bills, _ := jsonOf(t, body).(map[string]any)
	if code != 200 || len(bills["bills"].([]any)) != 1 || len(bills["allBillIds"].([]any)) != 1 || bills["timestamp"].(float64) <= 0 {
		t.Fatalf("dépenses : %d %s", code, body)
	}
	first := bills["bills"].([]any)[0].(map[string]any)
	if first["what"] != "Courses" || first["paymentmode"] != "c" || first["paymentmodeid"] != 1.0 || len(first["owers"].([]any)) != 3 {
		t.Errorf("dépense lue : %v", first)
	}
	// editRemoteBill : MoneyBuster compare le corps à l'identifiant (MoneyBusterServerSyncHelper.java:473).
	form.Set("what", "Marché")
	if code, body = do("PUT", edit, fmt.Sprintf("/bills/%d", billID), form); code != 200 || body != fmt.Sprint(billID) {
		t.Errorf("modification de dépense : %d %q", code, body)
	}
	if code, _ = do("PUT", maint, fmt.Sprintf("/members/%d", cleo), url.Values{"name": {"Cléo"}}); code != 401 {
		t.Errorf("membre modifié par un lien : %d", code)
	}
	// Lecture seule : lire passe, écrire est refusé comme sur la route OCS.
	if code, _ = do("GET", view, "/bills", nil); code != 200 {
		t.Errorf("lecture par lien en lecture seule : %d", code)
	}
	for _, rq := range []struct{ method, rest string }{{"POST", "/bills"}, {"PUT", fmt.Sprintf("/bills/%d", billID)}, {"DELETE", fmt.Sprintf("/bills/%d", billID)},
		{"POST", "/members"}, {"PUT", fmt.Sprintf("/members/%d", ana)}, {"DELETE", ""}} {
		if code, body = do(rq.method, view, rq.rest, form); code != 401 {
			t.Errorf("%s %s avec un lien en lecture seule : %d %s", rq.method, rq.rest, code, body)
		}
	}
	if n, _ := srv.st.CountBills("trip", BillFilter{}); n != 1 {
		t.Errorf("le lien en lecture a laissé %d dépenses", n)
	}
	// Mauvais jeton : même réponse qu'un projet qui n'existe pas, sans enveloppe OCS.
	code, body = do("GET", "inconnu", "", nil)
	if m, _ := jsonOf(t, body).(map[string]any); code != 401 || m["ocs"] != nil || m["message"] == nil {
		t.Errorf("mauvais jeton : %d %s", code, body)
	}
	// Un lien à mot de passe (importé de Cospend) exige le bon mot de passe.
	srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level, password) VALUES('trip','l','jeton-pw',2,'s3')`)
	if code, _ = raw(h, "GET", "/index.php/apps/cospend/api/projects/jeton-pw/faux", nil, "", ""); code != 401 {
		t.Errorf("mauvais mot de passe : %d", code)
	}
	if code, _ = raw(h, "GET", "/index.php/apps/cospend/api/projects/jeton-pw/s3", nil, "", ""); code != 200 {
		t.Errorf("bon mot de passe : %d", code)
	}
	// deleteRemoteBill : « OK » nu (MoneyBusterServerSyncHelper.java:446) ; 404 ensuite, que MoneyBuster traite comme supprimée (:455-461).
	if code, body = do("DELETE", edit, fmt.Sprintf("/bills/%d", billID), nil); code != 200 || body != "OK" {
		t.Errorf("suppression : %d %q", code, body)
	}
	if code, _ = do("DELETE", edit, "/bills/999", nil); code != 404 {
		t.Errorf("suppression d'une dépense inconnue : %d", code)
	}
	// Ni jeton ni mot de passe dans le journal, route OCS publique comprise.
	raw(h, "GET", ocsBase+"/public/projects/"+edit+"/no-pass", nil, "", "")
	for _, secret := range []string{edit, view, maint, "no-pass", "jeton-pw", "s3"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("le journal contient %q :\n%s", secret, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "{token}/{password}") {
		t.Errorf("le journal ne nomme pas la route :\n%s", logs.String())
	}
}

func TestLegacyAttemptsLimit(t *testing.T) {
	srv, c := setup(t)
	edit, _, _, _ := mbProject(t, srv, c)
	bad := "/index.php/apps/cospend/api/projects/inconnu/no-pass"
	for i := 0; i < maxFails; i++ {
		if code, _ := raw(c.h, "GET", bad, nil, "", ""); code != 401 {
			t.Fatalf("essai %d : %d", i, code)
		}
	}
	// L'adresse est bloquée, même avec le bon jeton, sur l'ancienne route comme sur la route OCS.
	if code, _ := raw(c.h, "GET", "/index.php/apps/cospend/api/projects/"+edit+"/no-pass", nil, "", ""); code != 429 {
		t.Errorf("après %d échecs : %d", maxFails, code)
	}
	if code, _ := raw(c.h, "GET", ocsBase+"/public/projects/"+edit+"/no-pass", nil, "", ""); code != 429 {
		t.Errorf("route OCS après %d échecs : %d", maxFails, code)
	}
}

// mbJoin refait le découpage de NewProjectFragment.applyMBLink (:716-747) et de DBProject.getRequestBaseUrl
// (:126-132) et rend l'adresse de projet, l'identifiant et le mot de passe que MoneyBuster retient.
func mbJoin(t *testing.T, link string) (serverURL, pid, password string) {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "cospend" && u.Scheme != "cospend+http") {
		t.Fatalf("lien illisible par MoneyBuster : %q", link)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if strings.HasSuffix(u.Path, "/") {
		pid = segs[len(segs)-1]
	} else {
		password, pid = segs[len(segs)-1], segs[len(segs)-2]
	}
	proto := "https"
	if u.Scheme == "cospend+http" {
		proto = "http"
	}
	serverURL = proto + "://" + u.Hostname()
	if u.Port() != "" {
		serverURL += ":" + u.Port()
	}
	return serverURL + regexp.MustCompile("/"+pid+"/"+password+"$").ReplaceAllString(u.Path, ""), pid, password
}

func TestMoneyBusterLinkIsServed(t *testing.T) {
	for _, public := range []string{"https://ardoise.example", "http://127.0.0.1:8080"} {
		srv, c := setup(t)
		srv.publicURL = public
		edit, _, _, _ := mbProject(t, srv, c)
		link := srv.mbLink(edit)
		wantScheme := map[bool]string{true: "cospend+http://", false: "cospend://"}[strings.HasPrefix(public, "http:")]
		if !strings.HasPrefix(link, wantScheme) {
			t.Fatalf("lien %q pour %s", link, public)
		}
		serverURL, pid, password := mbJoin(t, link)
		if serverURL != public+"/index.php/apps/cospend" || pid != edit || password != "no-pass" {
			t.Fatalf("MoneyBuster retient %q %q %q", serverURL, pid, password)
		}
		// Un mot de passe vide ferait passer MoneyBuster par le compte configuré : il ne doit pas l'être.
		if password == "" {
			t.Fatal("mot de passe vide")
		}
		for _, ocsMode := range []bool{false, true} {
			base := strings.TrimRight(serverURL, "/")
			target := base + "/api/projects/" + pid + "/" + url.PathEscape(password)
			if ocsMode {
				base = strings.ReplaceAll(base, "/index.php/apps/cospend", "/ocs/v2.php/apps/cospend")
				target = base + "/api/v1/public/projects/" + pid + "/" + url.PathEscape(password)
			}
			u, _ := url.Parse(target)
			code, body := raw(c.h, "GET", u.RequestURI(), nil, "", "")
			if code != 200 || !strings.Contains(body, `"name":"Trip"`) || strings.Contains(body, `"ocs"`) == !ocsMode {
				t.Errorf("OCS=%v : %s -> %d %s", ocsMode, u.RequestURI(), code, body)
			}
		}
	}
	srv, _ := setup(t)
	if srv.mbLink("abc") != "" {
		t.Error("lien produit sans adresse publique")
	}
}

func TestLinkQRCode(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	alice, bob := browser{t, h, "alice"}, browser{t, h, "bob"}
	alice.post("/projets", url.Values{"name": {"Trip"}})
	base := "/p/trip"
	alice.post(base+"/membres", url.Values{"id": {"0"}, "name": {"Bruno"}, "weight": {"1"}, "activated": {"1"}})
	ms, _ := srv.st.Members("trip", 0)
	var bruno int64
	for _, m := range ms {
		if m.Name == "Bruno" {
			bruno = m.ID
		}
	}
	alice.post(base+"/liens", url.Values{"member": {itoa(bruno)}, "level": {"2"}})
	links, _ := srv.st.Links("trip")
	token := links[0].Token

	page := alice.page(base + "/reglages/acces")
	qrURL := fmt.Sprintf("%s/liens/%d/qr.png", base, links[0].ID)
	wants(t, page, "cospend://ardoise.example/index.php/apps/cospend/"+token+"/no-pass", `href="cospend://ardoise.example/`,
		`src="`+qrURL+`"`, `alt="Code QR du lien MoneyBuster de Bruno"`, "Ouvrir dans MoneyBuster")
	if strings.Contains(page[strings.Index(page, `class="qr"`)-40:], "src=\""+base+"/liens/"+token) {
		t.Error("le jeton est dans l'adresse de l'image")
	}
	rec := alice.do("GET", qrURL, nil)
	want := qr.Encode
	code, _ := want("cospend://ardoise.example/index.php/apps/cospend/"+token+"/no-pass", qr.M)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "no-store" ||
		!bytes.Equal(rec.Body.Bytes(), code.PNG()) || !bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG")) {
		t.Errorf("image : code %d, %s, %s", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	if rec := alice.do("GET", fmt.Sprintf("%s/liens/%d/qr.png", base, links[0].ID+99), nil); rec.Code != 404 {
		t.Errorf("lien inconnu : %d", rec.Code)
	}
	// Ni un autre compte, ni un simple participant, ni l'invité ne reçoivent l'image.
	if rec := bob.do("GET", qrURL, nil); rec.Code != 404 {
		t.Errorf("autre compte : %d", rec.Code)
	}
	srv.st.db.Exec(`INSERT INTO shares(project_id, type, user_id, access_level) VALUES('trip','u','bob',3)`)
	if rec := bob.do("GET", qrURL, nil); rec.Code != 403 {
		t.Errorf("participant sans droit d'administration : %d", rec.Code)
	}
	if rec := (browser{t, h, ""}).do("GET", "/i/"+token+"/liens/"+itoa(links[0].ID)+"/qr.png", nil); rec.Code != 404 {
		t.Errorf("invité : %d", rec.Code)
	}
	if rec := (browser{t, h, ""}).do("GET", qrURL, nil); rec.Code != 401 {
		t.Errorf("sans identité : %d", rec.Code)
	}
	// Sans adresse publique : ni lien ni image.
	srv.publicURL = ""
	if page := alice.page(base + "/reglages/acces"); strings.Contains(page, "cospend://") || strings.Contains(page, `class="qr"`) {
		t.Error("QR ou lien affiché sans adresse publique")
	}
	if rec := alice.do("GET", qrURL, nil); rec.Code != 404 {
		t.Errorf("image sans adresse publique : %d", rec.Code)
	}
}

// parseLoginDataUrl d'AccountActivity.java:447-480, port fidèle : URLDecoder.decode est QueryUnescape.
func parseLoginDataURL(t *testing.T, data string) (server, user, password string) {
	t.Helper()
	const prefix = "nc://login/"
	if len(data) < len(prefix) || !strings.HasPrefix(data, prefix) {
		t.Fatalf("MoneyBuster n'intercepte que %s… : %q", prefix, data)
	}
	values := strings.Split(data[len(prefix):], "&")
	if len(values) < 1 || len(values) > 3 {
		t.Fatalf("%d éléments", len(values))
	}
	dec := func(s string) string {
		v, err := url.QueryUnescape(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, v := range values {
		switch {
		case strings.HasPrefix(v, "user:"):
			user = dec(v[len("user:"):])
		case strings.HasPrefix(v, "password:"):
			password = dec(v[len("password:"):])
		case strings.HasPrefix(v, "server:"):
			server = dec(v[len("server:"):])
		default:
			t.Fatalf("élément refusé par MoneyBuster : %q", v)
		}
	}
	return
}

func TestLoginFlow(t *testing.T) {
	srv, _ := setup(t)
	srv.userHeader, srv.publicURL = "Remote-User", "https://ardoise.example"
	h := srv.routes()
	logs := captureLog(t)

	if rec := (browser{t, h, ""}).do("GET", "/index.php/login/flow", nil); rec.Code != 401 {
		t.Errorf("sans identité : %d", rec.Code)
	}
	if rec := (browser{t, h, ""}).do("POST", "/index.php/login/flow", url.Values{}); rec.Code != 401 {
		t.Errorf("POST sans identité : %d", rec.Code)
	}
	// Un compte au nom piégeux : l'encodage doit survivre au décodage de MoneyBuster.
	for _, user := range []string{"alice", "ana lyse+x&y"} {
		b := browser{t, h, user}
		wants(t, b.page("/index.php/login/flow"), "Connecter MoneyBuster au compte "+user+" ?", `action="/index.php/login/flow"`)
		before, _ := srv.st.AppPasswords(user)
		if rec := b.do("POST", "/index.php/login/flow", url.Values{}, "Sec-Fetch-Site", "cross-site"); rec.Code != 403 {
			t.Errorf("POST venu d'un autre site : %d", rec.Code)
		}
		if after, _ := srv.st.AppPasswords(user); len(after) != len(before) {
			t.Fatalf("mot de passe créé par une requête refusée")
		}
		rec := b.do("POST", "/index.php/login/flow", url.Values{}, "Sec-Fetch-Site", "same-origin")
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("POST : %d %s", rec.Code, rec.Header().Get("Cache-Control"))
		}
		body := rec.Body.String()
		href := regexp.MustCompile(`href="(nc://login/[^"]+)"`).FindStringSubmatch(body)
		meta := regexp.MustCompile(`<meta http-equiv="refresh" content="0;url=(nc://login/[^"]+)">`).FindStringSubmatch(body)
		if href == nil || meta == nil || html.UnescapeString(href[1]) != html.UnescapeString(meta[1]) || strings.Contains(body, "<script>") {
			t.Fatalf("lien absent de la page :\n%s", body)
		}
		server, gotUser, password := parseLoginDataURL(t, html.UnescapeString(href[1]))
		if server != srv.publicURL || gotUser != user || len(password) != 32 {
			t.Fatalf("MoneyBuster retrouve %q %q %q", server, gotUser, password)
		}
		// CospendClientUtil.isValidLogin (:75-110) : ping en Basic sur <adresse>/ index.php/apps/cospend/api/ping, un tableau JSON.
		ping := "/" + "index.php/apps/cospend/api/ping"
		code, out := raw(h, "GET", ping, nil, gotUser, password)
		if arr, ok := jsonOf(t, out).([]any); code != 200 || !ok || len(arr) != 1 || arr[0] != user {
			t.Errorf("ping : %d %s", code, out)
		}
		if code, _ := raw(h, "GET", ping, nil, gotUser, "faux"); code != 401 {
			t.Errorf("ping avec un autre mot de passe : %d", code)
		}
		// Le mot de passe est visible et révocable dans « Mon compte ».
		wants(t, b.page("/compte"), "MoneyBuster, 01/01/1970")
		for _, secret := range []string{password, "nc://", "login/server"} {
			if strings.Contains(logs.String(), secret) {
				t.Errorf("le journal contient %q", secret)
			}
		}
	}
	// Sans adresse publique : l'explication, pas de lien faux, pas de mot de passe créé.
	srv.publicURL = ""
	b := browser{t, h, "carol"}
	rec := b.do("GET", "/index.php/login/flow", nil)
	wants(t, rec.Body.String(), "-public-url")
	rec = b.do("POST", "/index.php/login/flow", url.Values{})
	if pws, _ := srv.st.AppPasswords("carol"); rec.Code != 422 || len(pws) != 0 || strings.Contains(rec.Body.String(), "nc://") {
		t.Errorf("POST sans adresse publique : %d, %d mot(s) de passe", rec.Code, len(pws))
	}
}

// Une adresse publique illisible ne fait pas paniquer.
func TestMBLinkBadPublicURL(t *testing.T) {
	if (&server{publicURL: "https://x:80a"}).mbLink("abc") != "" {
		t.Fatal("lien produit pour une adresse illisible")
	}
}

// MoneyBuster demande l'avatar de chaque personne liée à un compte (NextcloudClient.java:109) et
// décode toute réponse < 400 comme une image : une page HTML en 200 le fait planter. Ardoise n'a
// pas d'avatar, la réponse doit rester une erreur.
func TestAvatarIsAnError(t *testing.T) {
	_, c := setup(t)
	if code, _ := raw(c.h, "GET", "/index.php/avatar/ana/45", nil, "", ""); code < 400 {
		t.Fatalf("avatar : %d, MoneyBuster le décoderait comme une image", code)
	}
}
