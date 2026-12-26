package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	oaPub      = "https://ardoise.example"
	oaVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk" // RFC 7636, annexe B
)

type oaEnv struct {
	t     *testing.T
	srv   *server
	h     http.Handler
	clock *int64
}

func oaSetup(t *testing.T) *oaEnv {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	clock := int64(1_000_000)
	srv := newServer(st)
	srv.now = func() int64 { return clock }
	srv.userHeader, srv.publicURL, srv.oauth = "Remote-User", oaPub, true
	e := &oaEnv{t, srv, srv.routes(), &clock}
	// alice a un projet, bob aucun.
	e.web("alice", "POST", "/projets", url.Values{"name": {"Maison"}})
	e.web("bob", "GET", "/projets", nil)
	return e
}

func (e *oaEnv) web(user, method, path string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	return browser{e.t, e.h, user}.do(method, path, form, headers...)
}

func (e *oaEnv) api(method, path, ctype, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", ctype)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *oaEnv) register(name string, uris ...string) (int, map[string]any) {
	j, _ := json.Marshal(map[string]any{"client_name": name, "redirect_uris": uris, "token_endpoint_auth_method": "none"})
	rec := e.api("POST", apiV1+"/oauth/register", "application/json", string(j), "")
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func oaChallenge(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (e *oaEnv) authQuery(client, redirect string, more ...string) url.Values {
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect}, "state": {"etat-1"},
		"code_challenge": {oaChallenge(oaVerifier)}, "code_challenge_method": {"S256"}, "resource": {oaPub + "/api/v1/mcp"}}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	return q
}

var oaLink = regexp.MustCompile(`<a class="btn btn-primary" href="([^"]+)"`)

// consent : la personne ouvre la page d'accord puis choisit ; rend l'adresse vers laquelle la page repart.
func (e *oaEnv) consent(user string, q url.Values, decision, access string) (*url.URL, int) {
	e.t.Helper()
	if rec := e.web(user, "GET", "/compte/autoriser?"+q.Encode(), nil); rec.Code != 200 {
		return nil, rec.Code
	}
	q.Set("decision", decision)
	q.Set("access", access)
	rec := e.web(user, "POST", "/compte/autoriser", q)
	m := oaLink.FindStringSubmatch(rec.Body.String())
	if rec.Code != 200 || m == nil {
		e.t.Fatalf("accord : %d\n%s", rec.Code, rec.Body)
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		e.t.Fatal(err)
	}
	return u, 200
}

func (e *oaEnv) token(form url.Values) (int, map[string]any) {
	rec := e.api("POST", apiV1+"/oauth/token", "application/x-www-form-urlencoded", form.Encode(), "")
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Header().Get("Cache-Control") != "no-store" {
		e.t.Errorf("la réponse du jeton doit être no-store")
	}
	return rec.Code, out
}

func (e *oaEnv) exchange(client, redirect, code, verifier string, more ...string) (int, map[string]any) {
	f := url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "redirect_uri": {redirect}, "code": {code}, "code_verifier": {verifier}}
	for i := 0; i+1 < len(more); i += 2 {
		f.Set(more[i], more[i+1])
	}
	return e.token(f)
}

// connect fait tout le parcours pour user et rend client, jetons.
func (e *oaEnv) connect(user, access string) (client, redirect, access1, refresh1 string) {
	e.t.Helper()
	redirect = oauthCallback
	_, reg := e.register("Claude", redirect)
	client = reg["client_id"].(string)
	back, _ := e.consent(user, e.authQuery(client, redirect), "allow", access)
	code := back.Query().Get("code")
	if code == "" {
		e.t.Fatalf("pas de code : %v", back)
	}
	status, tok := e.exchange(client, redirect, code, oaVerifier)
	if status != 200 {
		e.t.Fatalf("échange : %d %v", status, tok)
	}
	return client, redirect, tok["access_token"].(string), tok["refresh_token"].(string)
}

func (e *oaEnv) projects(token string) (int, []any) {
	rec := e.api("POST", apiV1+"/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`, token)
	var out struct {
		Result struct {
			Content []struct{ Text string }
		}
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	var l struct{ Projects []any }
	if len(out.Result.Content) > 0 {
		_ = json.Unmarshal([]byte(out.Result.Content[0].Text), &l)
	}
	return rec.Code, l.Projects
}

func TestOAuthOffByDefault(t *testing.T) {
	srv, _, _ := petiteSetup(t)
	h := srv.routes()
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/compte/autoriser"} {
		if rec := (browser{t, h, "alice"}).do("GET", p, nil); rec.Code != 404 {
			t.Errorf("%s éteint : %d", p, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", apiV1+"/mcp", strings.NewReader("{}")))
	if rec.Code != 401 || strings.Contains(rec.Header().Get("WWW-Authenticate"), "resource_metadata") {
		t.Errorf("sans OAuth, le 401 ne renvoie nulle part : %d %q", rec.Code, rec.Header())
	}
	if rec := httptest.NewRecorder(); true {
		req := httptest.NewRequest("POST", apiV1+"/oauth/register", strings.NewReader("{}"))
		h.ServeHTTP(rec, req)
		if rec.Code == 201 {
			t.Error("enregistrement ouvert alors que la fonction est éteinte")
		}
	}
}

func TestOAuthFullFlow(t *testing.T) {
	e := oaSetup(t)
	// 1. Le 401 renvoie vers les métadonnées de la ressource.
	rec := e.api("POST", apiV1+"/mcp", "application/json", "{}", "")
	want := `resource_metadata="` + oaPub + `/.well-known/oauth-protected-resource/api/v1/mcp"`
	if rec.Code != 401 || !strings.Contains(rec.Header().Get("WWW-Authenticate"), want) {
		t.Fatalf("401 : %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	getJSON := func(path string) map[string]any {
		r := e.api("GET", path, "", "", "")
		var m map[string]any
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &m) != nil {
			t.Fatalf("GET %s : %d", path, r.Code)
		}
		return m
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource/api/v1/mcp", "/.well-known/oauth-protected-resource"} {
		prm := getJSON(p)
		if prm["resource"] != oaPub+"/api/v1/mcp" || prm["authorization_servers"].([]any)[0] != oaPub {
			t.Errorf("%s : %v", p, prm)
		}
	}
	as := getJSON("/.well-known/oauth-authorization-server")
	if as["issuer"] != oaPub || as["authorization_endpoint"] != oaPub+"/compte/autoriser" || as["token_endpoint"] != oaPub+"/api/v1/oauth/token" ||
		as["registration_endpoint"] != oaPub+"/api/v1/oauth/register" || as["code_challenge_methods_supported"].([]any)[0] != "S256" ||
		as["token_endpoint_auth_methods_supported"].([]any)[0] != "none" || as["authorization_response_iss_parameter_supported"] != true {
		t.Errorf("métadonnées du serveur : %v", as)
	}

	// 2. Enregistrement, page d'accord, code.
	status, reg := e.register("Claude", oauthCallback)
	if status != 201 || reg["token_endpoint_auth_method"] != "none" {
		t.Fatalf("enregistrement : %d %v", status, reg)
	}
	client := reg["client_id"].(string)
	q := e.authQuery(client, oauthCallback)
	page := e.web("alice", "GET", "/compte/autoriser?"+q.Encode(), nil)
	body := page.Body.String()
	for _, s := range []string{"Claude", "alice", "claude.ai", `name="decision" value="allow"`} {
		if !strings.Contains(body, s) {
			t.Errorf("la page d'accord ne montre pas %q", s)
		}
	}
	if page.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(page.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("page encadrable : %v", page.Header())
	}
	back, _ := e.consent("alice", q, "allow", "write")
	if back.Host != "claude.ai" || back.Path != "/api/mcp/auth_callback" || back.Query().Get("state") != "etat-1" || back.Query().Get("iss") != oaPub {
		t.Fatalf("retour : %v", back)
	}
	code := back.Query().Get("code")

	// 3. Échange (PKCE) : une seule fois.
	status, tok := e.exchange(client, oauthCallback, code, oaVerifier, "resource", oaPub+"/api/v1/mcp")
	if status != 200 || tok["token_type"] != "Bearer" || tok["expires_in"] != float64(3600) || tok["refresh_token"] == "" {
		t.Fatalf("échange : %d %v", status, tok)
	}
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)
	if status, _ := e.exchange(client, oauthCallback, code, oaVerifier); status != 400 {
		t.Errorf("un code ne sert qu'une fois : %d", status)
	}

	// 4. Le jeton ouvre les projets de alice, et d'elle seule.
	if c, l := e.projects(access); c != 200 || len(l) != 1 {
		t.Errorf("projets de alice : %d %v", c, l)
	}
	_, _, bobAccess, _ := e.connect("bob", "write")
	if c, l := e.projects(bobAccess); c != 200 || len(l) != 0 {
		t.Errorf("bob ne voit rien d'alice : %d %v", c, l)
	}
	// Le jeton n'est lié qu'à la ressource MCP.
	if rec := e.api("GET", apiV1+"/projects", "", "", access); rec.Code != 401 {
		t.Errorf("jeton OAuth sur une autre route de l'API : %d", rec.Code)
	}
	// L'ancien jeton manuel marche toujours.
	pw, _ := e.srv.st.NewAppPassword("alice", "manuel", 1)
	if c, l := e.projects(pw); c != 200 || len(l) != 1 {
		t.Errorf("mot de passe d'appli : %d %v", c, l)
	}
	// Seules les empreintes sont gardées.
	var n int
	_ = e.srv.st.db.QueryRow(`SELECT count(*) FROM oauth_grants WHERE access_hash=? OR refresh_hash=? OR access_hash LIKE 'oat_%' OR refresh_hash LIKE 'ort_%'`, access, refresh).Scan(&n)
	if n != 0 {
		t.Error("un jeton est gardé en clair")
	}

	// 5. Renouvellement : l'ancien couple cesse de marcher, le rejouer coupe l'accès.
	status, tok2 := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}})
	if status != 200 || tok2["access_token"] == access || tok2["refresh_token"] == refresh {
		t.Fatalf("renouvellement : %d %v", status, tok2)
	}
	if c, _ := e.projects(access); c != 401 {
		t.Errorf("l'ancien jeton d'accès : %d", c)
	}
	access2, refresh2 := tok2["access_token"].(string), tok2["refresh_token"].(string)
	if c, l := e.projects(access2); c != 200 || len(l) != 1 {
		t.Errorf("nouveau jeton : %d", c)
	}
	if status, out := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}}); status != 400 || out["error"] != "invalid_grant" {
		t.Errorf("rejouer un ancien jeton de renouvellement : %d %v", status, out)
	}
	if c, _ := e.projects(access2); c != 401 {
		t.Errorf("la réutilisation aurait dû couper l'accès : %d", c)
	}
	if status, _ := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh2}}); status != 400 {
		t.Errorf("le jeton de renouvellement d'un accès coupé : %d", status)
	}
}

func TestOAuthExpiryAndRevocation(t *testing.T) {
	e := oaSetup(t)
	client, _, access, refresh := e.connect("alice", "write")
	if account := e.web("alice", "GET", "/compte", nil).Body.String(); !strings.Contains(account, "Assistants connectés") || !strings.Contains(account, "Claude") || !strings.Contains(account, "lecture et saisie") {
		t.Errorf("Mon compte ne liste pas l'assistant")
	}
	*e.clock += oauthAccessLife + 1
	rec := e.api("POST", apiV1+"/mcp", "application/json", "{}", access)
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("jeton périmé : %d %s", rec.Code, rec.Body)
	}
	status, tok := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}})
	if status != 200 {
		t.Fatalf("renouvellement après expiration : %d %v", status, tok)
	}
	access = tok["access_token"].(string)
	if c, _ := e.projects(access); c != 200 {
		t.Fatalf("jeton renouvelé : %d", c)
	}
	// Le renouvellement lui-même périme.
	*e.clock += oauthRefreshLife + 1
	if status, _ := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {tok["refresh_token"].(string)}}); status != 400 {
		t.Errorf("renouvellement périmé : %d", status)
	}

	// Retrait depuis Mon compte : immédiat, et seulement par son propriétaire.
	client, _, access, _ = e.connect("alice", "write")
	var id int64
	_ = e.srv.st.db.QueryRow(`SELECT id FROM oauth_grants WHERE client_id=?`, client).Scan(&id)
	path := "/compte/assistants/" + strconv.FormatInt(id, 10) + "/supprimer"
	e.web("bob", "POST", path, url.Values{})
	if c, _ := e.projects(access); c != 200 {
		t.Fatalf("bob a retiré l'accès d'alice : %d", c)
	}
	if rec := e.web("alice", "POST", path, url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("retrait : %d", rec.Code)
	}
	if c, _ := e.projects(access); c != 401 {
		t.Errorf("le jeton marche encore après le retrait : %d", c)
	}
	if status, _ := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {refresh}}); status != 400 {
		t.Errorf("renouvellement après retrait : %d", status)
	}
}

func TestOAuthReadOnly(t *testing.T) {
	e := oaSetup(t)
	_, _, access, _ := e.connect("alice", "read")
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_expense","arguments":{"project_id":"maison","what":"Pain","amount":2,"payer_id":1,"ower_ids":[1]}}}`
	rec := e.api("POST", apiV1+"/mcp", "application/json", call, access)
	if !strings.Contains(rec.Body.String(), "may only read") {
		t.Errorf("une lecture seule a pu saisir : %s", rec.Body)
	}
	if c, l := e.projects(access); c != 200 || len(l) != 1 {
		t.Errorf("lecture : %d %v", c, l)
	}
}

func TestOAuthRegisterRefusals(t *testing.T) {
	e := oaSetup(t)
	for _, uris := range [][]string{
		{"https://evil.example/cb"}, {"http://evil.example/cb"}, {"http://localhost/cb"}, {"http://localhost:1234"}, {"http://localhost:1234/cb?x=1"},
		{"http://user@localhost:1234/cb"}, {"https://claude.ai/api/mcp/auth_callback/"}, {"https://claude.ai/other"}, {"javascript:alert(1)"}, {},
		{oauthCallback, "https://evil.example/cb"},
	} {
		*e.clock += failWindow + 1 // chaque appel compte dans la limite de débit : on la laisse retomber
		if status, out := e.register("X", uris...); status != 400 {
			t.Errorf("%v accepté : %d %v", uris, status, out)
		}
	}
	// Client confidentiel : refusé.
	*e.clock += failWindow + 1
	rec := e.api("POST", apiV1+"/oauth/register", "application/json", `{"redirect_uris":["`+oauthCallback+`"],"token_endpoint_auth_method":"client_secret_basic"}`, "")
	if rec.Code != 400 {
		t.Errorf("client confidentiel : %d", rec.Code)
	}
	*e.clock += failWindow + 1
	if status, _ := e.register("Claude Code", "http://127.0.0.1:53124/callback"); status != 201 {
		t.Errorf("boucle locale refusée : %d", status)
	}
	// Le nom est nettoyé et échappé à l'affichage.
	*e.clock += failWindow + 1
	_, reg := e.register("<script>alert(1)</script>\x00"+strings.Repeat("é", 100), oauthCallback)
	page := e.web("alice", "GET", "/compte/autoriser?"+e.authQuery(reg["client_id"].(string), oauthCallback).Encode(), nil).Body.String()
	if strings.Contains(page, "<script>alert") || !strings.Contains(page, "&lt;script&gt;") {
		t.Errorf("nom du client mal échappé")
	}
	// Limite de débit par adresse : dix enregistrements en dix minutes.
	*e.clock += failWindow + 1
	got := 0
	for i := 0; i < 20; i++ {
		if status, _ := e.register("Claude", oauthCallback); status == 429 {
			got = i
			break
		}
	}
	if got == 0 {
		t.Error("l'enregistrement n'est pas limité")
	}
	*e.clock += failWindow + 1
	if status, _ := e.register("Claude", oauthCallback); status != 201 {
		t.Errorf("la limite doit retomber : %d", status)
	}
}

func TestOAuthAuthorizeRefusals(t *testing.T) {
	e := oaSetup(t)
	_, reg := e.register("Claude", oauthCallback)
	client := reg["client_id"].(string)
	// Client ou adresse de retour inconnus : page d'erreur, jamais de redirection.
	for name, q := range map[string]url.Values{
		"client inconnu":       e.authQuery("c_inconnu", oauthCallback),
		"adresse non inscrite": e.authQuery(client, "https://evil.example/cb"),
		"adresse voisine":      e.authQuery(client, oauthCallback+"/"),
		"sans client":          e.authQuery("", oauthCallback),
	} {
		rec := e.web("alice", "GET", "/compte/autoriser?"+q.Encode(), nil)
		if rec.Code != 400 || rec.Header().Get("Location") != "" {
			t.Errorf("%s : %d %q", name, rec.Code, rec.Header().Get("Location"))
		}
		if rec := e.web("alice", "POST", "/compte/autoriser", q); rec.Code != 400 || strings.Contains(rec.Body.String(), "code=") {
			t.Errorf("%s en POST : %d", name, rec.Code)
		}
	}
	// Autres défauts : renvoi à l'adresse inscrite, avec l'erreur.
	for name, c := range map[string]struct {
		more []string
		err  string
	}{
		"sans défi":       {[]string{"code_challenge", ""}, "invalid_request"},
		"défi trop court": {[]string{"code_challenge", "abc"}, "invalid_request"},
		"méthode plain":   {[]string{"code_challenge_method", "plain"}, "invalid_request"},
		"sans méthode":    {[]string{"code_challenge_method", ""}, "invalid_request"},
		"flux implicite":  {[]string{"response_type", "token"}, "unsupported_response_type"},
		"autre ressource": {[]string{"resource", "https://autre.example/api/v1/mcp"}, "invalid_target"},
	} {
		rec := e.web("alice", "GET", "/compte/autoriser?"+e.authQuery(client, oauthCallback, c.more...).Encode(), nil)
		loc, _ := url.Parse(rec.Header().Get("Location"))
		if rec.Code != 302 || loc == nil || loc.Host != "claude.ai" || loc.Query().Get("error") != c.err || loc.Query().Get("code") != "" || loc.Query().Get("iss") != oaPub {
			t.Errorf("%s : %d %q", name, rec.Code, rec.Header().Get("Location"))
		}
		// Le même défaut en POST ne donne jamais de code.
		q := e.authQuery(client, oauthCallback, c.more...)
		q.Set("decision", "allow")
		if m := oaLink.FindStringSubmatch(e.web("alice", "POST", "/compte/autoriser", q).Body.String()); m == nil || strings.Contains(m[1], "code=") {
			t.Errorf("%s en POST : un code a été donné", name)
		}
	}
	// Refus de la personne.
	back, _ := e.consent("alice", e.authQuery(client, oauthCallback), "deny", "write")
	if back.Query().Get("error") != "access_denied" || back.Query().Get("code") != "" || back.Query().Get("state") != "etat-1" {
		t.Errorf("refus : %v", back)
	}
	// Sans identité : pas de page d'accord.
	if rec := e.web("", "GET", "/compte/autoriser?"+e.authQuery(client, oauthCallback).Encode(), nil); rec.Code != 401 {
		t.Errorf("sans Remote-User : %d", rec.Code)
	}
	// Un envoi venu d'un autre site est refusé (protection contre le CSRF), sans rien accorder.
	q := e.authQuery(client, oauthCallback)
	q.Set("decision", "allow")
	if rec := e.web("alice", "POST", "/compte/autoriser", q, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"); rec.Code != 403 || strings.Contains(rec.Body.String(), "code=") {
		t.Errorf("POST d'un autre site : %d", rec.Code)
	}
}

func TestOAuthTokenRefusals(t *testing.T) {
	e := oaSetup(t)
	_, reg := e.register("Claude", oauthCallback)
	client := reg["client_id"].(string)
	_, reg2 := e.register("Autre", oauthCallback)
	other := reg2["client_id"].(string)
	fresh := func() string {
		back, _ := e.consent("alice", e.authQuery(client, oauthCallback), "allow", "write")
		return back.Query().Get("code")
	}
	for name, c := range map[string]struct {
		verifier string
		more     []string
		client   string
	}{
		"mauvais vérificateur":    {"A" + oaVerifier[1:], nil, client},
		"vérificateur trop court": {"abc", nil, client},
		"autre client":            {oaVerifier, nil, other},
		"autre adresse":           {oaVerifier, []string{"redirect_uri", "https://claude.ai/api/mcp/x"}, client},
		"autre ressource":         {oaVerifier, []string{"resource", "https://autre.example/api/v1/mcp"}, client},
		"sans adresse":            {oaVerifier, []string{"redirect_uri", ""}, client},
	} {
		*e.clock += failWindow + 1 // la limite de débit retombe entre deux essais
		if status, out := e.exchange(c.client, oauthCallback, fresh(), c.verifier, c.more...); status != 400 || out["access_token"] != nil {
			t.Errorf("%s : %d %v", name, status, out)
		}
	}
	// Un code essayé avec un mauvais vérificateur est brûlé.
	*e.clock += failWindow + 1
	code := fresh()
	e.exchange(client, oauthCallback, code, "A"+oaVerifier[1:])
	if status, _ := e.exchange(client, oauthCallback, code, oaVerifier); status != 400 {
		t.Errorf("un code raté doit être brûlé : %d", status)
	}
	// Un code périmé.
	code = fresh()
	*e.clock += failWindow + 1
	if status, _ := e.exchange(client, oauthCallback, code, oaVerifier); status != 400 {
		t.Errorf("code périmé : %d", status)
	}
	// Inconnu, vide, mauvais type, mauvais client au renouvellement.
	*e.clock += failWindow + 1
	if status, _ := e.exchange(client, oauthCallback, "inconnu", oaVerifier); status != 400 {
		t.Errorf("code inconnu : %d", status)
	}
	if status, out := e.token(url.Values{"grant_type": {"password"}}); status != 400 || out["error"] != "unsupported_grant_type" {
		t.Errorf("grant_type password : %d %v", status, out)
	}
	*e.clock += failWindow + 1
	_, _, _, refresh := e.connect("alice", "write")
	if status, _ := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {other}, "refresh_token": {refresh}}); status != 400 {
		t.Errorf("renouvellement par un autre client : %d", status)
	}
	// Corps JSON au lieu d'un formulaire.
	*e.clock += failWindow + 1
	if rec := e.api("POST", apiV1+"/oauth/token", "application/json", `{"grant_type":"refresh_token"}`, ""); rec.Code != 400 {
		t.Errorf("corps JSON : %d", rec.Code)
	}
	// Dix refus : l'adresse est bloquée, même pour un bon échange.
	*e.clock += failWindow + 1
	for i := 0; i < maxFails; i++ {
		e.exchange(client, oauthCallback, "inconnu", oaVerifier)
	}
	if status, _ := e.exchange(client, oauthCallback, fresh(), oaVerifier); status != 429 {
		t.Errorf("après trop d'échecs : %d", status)
	}
}

func TestOAuthGrantsCapAndURL(t *testing.T) {
	e := oaSetup(t)
	for i := 0; i < oauthGrantsMax+3; i++ {
		*e.clock += 700 // sous la limite de débit de l'enregistrement
		e.connect("alice", "write")
	}
	rows, _ := e.srv.st.OAuthGrants("alice")
	if len(rows) != oauthGrantsMax {
		t.Errorf("accès gardés : %d", len(rows))
	}
	for u, ok := range map[string]bool{"https://a.example": true, "http://localhost:8080": true, "http://127.0.0.1:1": true, "http://a.example": false,
		"https://a.example/chemin": false, "": false, "https://a.example?x=1": false, "ftp://a.example": false} {
		if (checkOAuthURL(u) == nil) != ok {
			t.Errorf("checkOAuthURL(%q) : %v", u, checkOAuthURL(u))
		}
	}
}
